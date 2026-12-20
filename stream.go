package main

import (
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/types"
)

// Streaming tuning. A player needs the bytes just ahead of its position, in order, and fast enough
// to stay ahead of the bitrate. We don't know the bitrate, but a movie's average bitrate is well
// approximated by file size / typical runtime, so every window is sized from that: a 2 GB 1080p
// file (~0.4 MB/s) gets a small window, a 60 GB 4K remux (~11 MB/s) a very large one.
const (
	assumedRuntimeSec = 5400.0 // 90 min
	minBitrate        = 0.3 * (1 << 20)
	maxBitrate        = 40.0 * (1 << 20)
	readaheadSec      = 45.0 // seconds of video the library keeps fetching ahead of the player
	hotWindowSec      = 12.0 // seconds right at the playhead that get top request priority
	maxReadahead      = 384 << 20
	minReadahead      = 24 << 20
	minHotWindow      = 8 << 20
	tailPrefetchBytes = 8 << 20 // container indexes (mkv cues, mp4 moov) often sit at the end
)

func streamBitrate(size int64) float64 {
	b := float64(size) / assumedRuntimeSec
	return min(max(b, minBitrate), maxBitrate)
}

func streamReadahead(size int64) int64 {
	return min(max(int64(streamBitrate(size)*readaheadSec), minReadahead), maxReadahead)
}

func streamHotWindow(size int64) int64 {
	return max(int64(streamBitrate(size)*hotWindowSec), minHotWindow)
}

// tuneReader applies the readahead window for file f to a reader. cache > 0 is the rolling-cache
// size of a stream-only torrent: there the reader looks ahead over 70% of the cache, so a
// high-bitrate file keeps a deep buffer of whatever the swarm can deliver; recycled pieces behind
// the playhead make room for it.
func tuneReader(r torrent.Reader, f *torrent.File, cache int64) {
	ra := streamReadahead(f.Length())
	if cache > 0 {
		// fill the cache: on a line slower than the video this is the buffer the player waits
		// for (see smartTick), on a fast line it is a deep cushion; disk use stays at the cache
		ra = max(ra, cache*7/10)
	}
	r.SetResponsive() // hand data to the player as soon as chunks arrive, don't wait for piece hashing
	r.SetReadaheadFunc(func(torrent.ReadaheadContext) int64 { return ra })
}

// hotWindow tracks the pieces a single player connection has raised to top priority.
type hotWindow struct{ lo, hi int } // [lo, hi)

// StreamHot gives the pieces in [pos, pos+window) of file idx top priority (above the reader's own
// readahead tier, which the library orders rarest-first), and releases the ones left behind.
func (m *Manager) StreamHot(hash string, idx int, pos int64, w *hotWindow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, err := m.get(hash)
	if err != nil || it.t.Info() == nil {
		return
	}
	files := it.t.Files()
	if idx < 0 || idx >= len(files) {
		return
	}
	f := files[idx]
	pl := it.t.Info().PieceLength
	if pl <= 0 {
		return
	}
	lo := int((f.Offset() + pos) / pl)
	hi := int((f.Offset() + min(pos+streamHotWindow(f.Length()), f.Length()) + pl - 1) / pl)
	hi = min(hi, f.EndPieceIndex())
	lo = max(lo, f.BeginPieceIndex())
	if w.hi > w.lo { // release pieces that fell out of the window
		for p := w.lo; p < w.hi; p++ {
			if p < lo || p >= hi {
				it.t.Piece(p).SetPriority(types.PiecePriorityNone)
			}
		}
	}
	for p := lo; p < hi; p++ {
		if !it.t.PieceState(p).Complete {
			it.t.Piece(p).SetPriority(types.PiecePriorityHigh)
		}
	}
	w.lo, w.hi = lo, hi
}

// StreamHotRelease drops a connection's window when it closes.
func (m *Manager) StreamHotRelease(hash string, w *hotWindow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, err := m.get(hash)
	if err != nil || it.t.Info() == nil {
		return
	}
	for p := w.lo; p < w.hi; p++ {
		it.t.Piece(p).SetPriority(types.PiecePriorityNone)
	}
	*w = hotWindow{}
}

// prefetchTail raises the last few MB of the file once, so the player finds the container index
// (mkv cues / mp4 moov) immediately instead of stalling on its first seek.
func (m *Manager) prefetchTail(it *item, f *torrent.File) {
	if it.tailDone == nil {
		it.tailDone = map[int]bool{}
	}
	idx := f.BeginPieceIndex()
	if it.tailDone[idx] {
		return
	}
	it.tailDone[idx] = true
	pl := it.t.Info().PieceLength
	if pl <= 0 {
		return
	}
	n := int(tailPrefetchBytes/pl) + 1
	for p := max(f.EndPieceIndex()-n, f.BeginPieceIndex()); p < f.EndPieceIndex(); p++ {
		if !it.t.PieceState(p).Complete {
			it.t.Piece(p).SetPriority(types.PiecePriorityHigh)
		}
	}
}

// StreamHealth reports, for the player's position frac (0..1) in file idx: the torrent's download
// rate (bytes/s), how many bytes from that position on are already downloaded without a gap, the
// file's length, and whether everything from there to the end is already here.
func (m *Manager) StreamHealth(hash string, idx int, frac float64) (rate float64, ahead, flen int64, done bool, cache int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, err := m.get(hash)
	if err != nil || it.t.Info() == nil {
		return
	}
	files := it.t.Files()
	if idx < 0 || idx >= len(files) {
		return
	}
	f := files[idx]
	flen, rate = f.Length(), it.downRate
	if it.ring != nil {
		cache = it.ring.budget
	}
	pl := it.t.Info().PieceLength
	if pl <= 0 || flen <= 0 {
		return
	}
	frac = min(max(frac, 0), 1)
	pos := int64(frac * float64(flen))
	p, end := int((f.Offset()+pos)/pl), f.EndPieceIndex()
	for p < end && it.t.PieceState(p).Complete {
		p++
	}
	ahead = min(max(int64(p)*pl-(f.Offset()+pos), 0), flen-pos)
	return rate, ahead, flen, p >= end, cache
}

// streamHealth reports download progress around the playhead (see Manager.StreamHealth).
type streamHealth func(frac float64) (rate float64, ahead, flen int64, done bool, cache int64)

// playJob is what the built-in player should play: the stream URL, its title, download progress,
// where to start (resume), and a callback that records how far it was watched.
type playJob struct {
	url, title string
	health     streamHealth
	startMs    int64
	onPos      func(posMs, lenMs int64)
}
