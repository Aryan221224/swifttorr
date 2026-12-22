package main

import (
	"sort"
	"sync"
	"time"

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
	hotWindowSec      = 15.0 // seconds right at the playhead that rank above the deep readahead
	urgentSec         = 3.0  // the first of those seconds: the library's top priority
	maxHotWindow      = 256 << 20
	minUrgent         = 8 << 20
	maxUrgent         = 48 << 20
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
	return min(max(int64(streamBitrate(size)*hotWindowSec), minHotWindow), maxHotWindow)
}

// streamUrgent is the slice right at the playhead fetched before anything else.
func streamUrgent(size int64) int64 {
	return min(max(int64(streamBitrate(size)*urgentSec), minUrgent), maxUrgent)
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

// hotWindow tracks the pieces a single player connection has raised above the reader's readahead.
type hotWindow struct {
	lo, hi   int // [lo, hi)
	init     bool
	lastPos  int64
	stallAt  time.Time // when the player started waiting on the piece at its position
	lastDrop time.Time
}

// StreamHot ranks the pieces just ahead of the player above the reader's own readahead tier.
// The library fetches pieces of equal priority rarest-first, so one wide tier arrives scattered and
// the player waits for a gap while gigabytes further on are downloading. Two narrow tiers fix that:
// the next ~3 s of video at Now (the library's top priority), the ~12 s after it at Next, and only
// then the deep readahead (Readahead) that fills the rolling cache. Pieces left behind are released.
func (m *Manager) StreamHot(hash string, idx int, pos int64, waiting time.Duration, w *hotWindow) {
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
	pos = min(max(pos, 0), f.Length())
	pieceAt := func(off int64) int { return int((f.Offset() + off) / pl) }
	lo := max(pieceAt(pos), f.BeginPieceIndex())
	hi := min(int((f.Offset()+min(pos+streamHotWindow(f.Length()), f.Length())+pl-1)/pl), f.EndPieceIndex())
	urg := min(int((f.Offset()+min(pos+streamUrgent(f.Length()), f.Length())+pl-1)/pl), hi)
	urg = min(max(urg, lo+2), hi) // at least the current and the next piece
	if w.hi > w.lo {
		for p := w.lo; p < w.hi; p++ {
			if p < lo || p >= hi {
				it.t.Piece(p).SetPriority(types.PiecePriorityNone)
			}
		}
	}
	for p := lo; p < hi; p++ {
		if it.t.PieceState(p).Complete {
			continue
		}
		if p < urg {
			it.t.Piece(p).SetPriority(types.PiecePriorityNow)
		} else {
			it.t.Piece(p).SetPriority(types.PiecePriorityNext)
		}
	}
	w.lo, w.hi = lo, hi
	now := time.Now()
	// Seek: a new player connection starting away from where the player was. Every peer still has
	// a full queue of block requests for the old position (often 100 MB+), which would arrive first;
	// cancel those so the new position is requested at once. Reads of the container index near
	// the end of the file don't count.
	first := !w.init
	w.init = true
	nearEnd := pos >= f.Length()-seekTailZone
	if first && it.hotSet && !nearEnd && (lo >= it.hotHi || hi <= it.hotLo) && now.Sub(it.lastFlush) > flushEvery {
		it.lastFlush = now
		go flushRequests(it.t)
	}
	if !nearEnd {
		it.hotLo, it.hotHi, it.hotSet = lo, hi, true
	}
	// Straggler guard: the player has been blocked in a read for a few seconds (not merely
	// paused, e.g. by smart buffering: then nothing is being read). Usually a slow peer is
	// sitting on blocks of that piece while fast peers have finished everything after it;
	// re-issuing the requests, then dropping the slowest peers, hands those blocks to fast ones.
	if waiting > 0 && pos < f.Length() && !it.t.PieceState(lo).Complete {
		if w.stallAt.IsZero() {
			w.stallAt = now.Add(-waiting)
		}
		if now.Sub(w.stallAt) > stallBeforeDrop && now.Sub(w.lastDrop) > dropEvery {
			// first re-issue every request in priority order; if the wait goes on, also drop the
			// slowest peers
			again := !w.lastDrop.IsZero() && w.lastDrop.After(w.stallAt)
			w.lastDrop = now
			t := it.t
			go func() {
				if again {
					dropStragglers(t)
				}
				flushRequests(t)
			}()
		}
	} else {
		w.stallAt = time.Time{}
	}
	w.lastPos = pos
}

// flushRequests cancels every outstanding block request for pieces below the player's tiers
// (Now / Next), so the freed slots go to the pieces at the playhead at once. Peers stay connected
// and interested (switching downloading off and on would tell them "not interested", and seeds
// then drop the connection).
func flushRequests(t *torrent.Torrent) {
	t.CancelRequestsBelow(types.PiecePriorityNext)
}

const (
	seekTailZone     = 64 << 20
	flushEvery       = 1500 * time.Millisecond
	stallBeforeDrop  = 2500 * time.Millisecond
	dropEvery        = 4 * time.Second
	dropMaxPerRound  = 3
	dropKeepConns    = 12
	dropMinAge       = 15 * time.Second
	dropMinTotalRate = 512 << 10 // only when the swarm as a whole is delivering
)

var peerSeen sync.Map // *torrent.PeerConn -> time first seen

// dropStragglers closes up to dropMaxPerRound of the slowest peers that have been sending, slowly,
// for a while. Their outstanding requests are re-issued to faster peers. Peers that send nothing
// (usually choking us) hold no requests and are left alone; dropped peers may reconnect later.
func dropStragglers(t *torrent.Torrent) {
	conns := t.PeerConns()
	if len(conns) <= dropKeepConns {
		return
	}
	type pr struct {
		c    *torrent.PeerConn
		rate float64
	}
	now := time.Now()
	var total float64
	var cand []pr
	for _, c := range conns {
		r := c.Stats().DownloadRate
		total += r
		v, _ := peerSeen.LoadOrStore(c, now)
		if r > 0 && now.Sub(v.(time.Time)) >= dropMinAge {
			cand = append(cand, pr{c, r})
		}
	}
	if total < dropMinTotalRate {
		return
	}
	limit := max(48<<10, total/40) // slower than 2.5% of the swarm (at least 48 KB/s)
	sort.Slice(cand, func(i, j int) bool { return cand[i].rate < cand[j].rate })
	n := 0
	for _, x := range cand {
		if x.rate >= limit || n >= dropMaxPerRound || len(conns)-n <= dropKeepConns {
			break
		}
		_ = x.c.Close()
		peerSeen.Delete(x.c)
		n++
	}
	// forget peers that are gone
	live := make(map[*torrent.PeerConn]bool, len(conns))
	for _, c := range conns {
		live[c] = true
	}
	peerSeen.Range(func(k, _ any) bool {
		if c := k.(*torrent.PeerConn); !live[c] && c.Torrent() == t {
			peerSeen.Delete(k)
		}
		return true
	})
}

// StreamHotRelease drops a connection's window when it closes, and cancels the block requests
// still queued for it: a closed player must not keep pulling data it will never read.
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
	if w.hi > w.lo {
		go flushRequests(it.t)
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
			it.t.Piece(p).SetPriority(types.PiecePriorityNext)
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
	opts       []string // extra libvlc media options (a web video's HTTP headers)
	health     streamHealth
	startMs    int64
	onPos      func(posMs, lenMs int64)
	// a web video's qualities: the player's Quality menu lists them and switchQual gives the job
	// that plays quality i (the player resumes it at the same position)
	quals      []string
	qualCur    int
	switchQual func(i int) (playJob, error)
	auto       bool // the quality was left to SwiftTorr
}
