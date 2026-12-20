package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// ringStore is the storage behind "Play": a fixed-size rolling cache in a single file. Pieces are
// kept in slots; once the cache is full, the least recently used finished piece (normally one you
// have already watched) is recycled for the next one. So a 100 GB 4K remux streams through a
// cache of a couple of GB, and one big file is far faster to write than many small ones.
//
// The torrent library is told the cache size (TorrentImpl.Capacity), so it only requests the most
// wanted pieces — the ones at and just ahead of the playhead — up to that size.
type ringStore struct {
	path   string
	budget int64

	mu       sync.Mutex
	f        *os.File
	pieceLen int64
	slots    int64       // slots in use (file grows one slot at a time up to the budget)
	maxSlots int64       // budget in slots
	slotOf   map[int]int // piece -> slot
	pieceAt  []int       // slot -> piece (-1 free)
	complete map[int]bool
	used     map[int]time.Time // last read or write, for LRU
	pinned   map[int]bool      // container headers / index: never recycled
	capFn    func() (int64, bool)

	onEvict func(piece int) // tells the torrent the piece is gone (set once the torrent exists)
}

// minStreamCache is the smallest cache that still holds the read-ahead of a high-bitrate file
// (a variable so tests can use tiny caches).
var minStreamCache int64 = 512 << 20

func newRingStore(path string, budget int64) *ringStore {
	return &ringStore{path: path, budget: max(budget, minStreamCache)}
}

// OpenTorrent implements storage.ClientImpl.
func (r *ringStore) OpenTorrent(_ context.Context, info *metainfo.Info, _ metainfo.Hash) (storage.TorrentImpl, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		return storage.TorrentImpl{}, err
	}
	// a fresh cache every time: nothing to trust from a previous run
	f, err := os.OpenFile(r.path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return storage.TorrentImpl{}, err
	}
	r.f = f
	r.pieceLen = info.PieceLength
	r.maxSlots = max(r.budget/r.pieceLen, 4)
	r.slotOf, r.complete, r.used, r.pinned = map[int]int{}, map[int]bool{}, map[int]time.Time{}, map[int]bool{}
	r.pieceAt = nil
	r.slots = 0
	// pin the first and last pieces of each media file: players read the header and the index
	// (mkv cues / mp4 moov) at the start and on every seek
	var offset int64
	for _, fi := range info.UpvertedFiles() {
		if fi.Length >= 64<<20 {
			first := int(offset / r.pieceLen)
			last := int((offset + fi.Length - 1) / r.pieceLen)
			r.pinned[first], r.pinned[last] = true, true
		}
		offset += fi.Length
	}
	budget := r.maxSlots * r.pieceLen
	r.capFn = func() (int64, bool) { return budget, true }
	return storage.TorrentImpl{
		Piece:    func(p metainfo.Piece) storage.PieceImpl { return ringPiece{r, p.Index()} },
		Close:    r.close,
		Capacity: &r.capFn,
	}, nil
}

func (r *ringStore) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	_ = os.Remove(r.path)
	return err
}

// usedBytes is how much disk the cache takes now.
func (r *ringStore) usedBytes() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.slots * r.pieceLen
}

// slotFor returns the slot holding piece i, allocating one (recycling the least recently used
// finished piece if the cache is full) when alloc is set.
func (r *ringStore) slotFor(i int, alloc bool) (int, error) {
	if s, ok := r.slotOf[i]; ok {
		return s, nil
	}
	if !alloc {
		return -1, io.ErrUnexpectedEOF
	}
	if r.f == nil {
		return -1, errors.New("stream cache closed")
	}
	for s, p := range r.pieceAt { // a slot freed earlier
		if p < 0 {
			return r.take(s, i), nil
		}
	}
	if r.slots < r.maxSlots {
		r.slots++
		r.pieceAt = append(r.pieceAt, -1)
		return r.take(int(r.slots-1), i), nil
	}
	victim, vs := -1, -1
	var oldest time.Time
	for s, p := range r.pieceAt {
		// only finished pieces: a half-written piece may still be completing
		if p < 0 || !r.complete[p] || r.pinned[p] {
			continue
		}
		if victim < 0 || r.used[p].Before(oldest) {
			victim, vs, oldest = p, s, r.used[p]
		}
	}
	if victim < 0 { // everything in the cache is still needed: grow by one slot
		r.slots++
		r.pieceAt = append(r.pieceAt, -1)
		return r.take(int(r.slots-1), i), nil
	}
	delete(r.slotOf, victim)
	delete(r.complete, victim)
	delete(r.used, victim)
	if cb := r.onEvict; cb != nil {
		go cb(victim) // the library takes its own lock: never call it from inside storage
	}
	return r.take(vs, i), nil
}

func (r *ringStore) take(s, i int) int {
	r.pieceAt[s] = i
	r.slotOf[i] = s
	r.used[i] = time.Now()
	return s
}

type ringPiece struct {
	r *ringStore
	i int
}

func (p ringPiece) ReadAt(b []byte, off int64) (int, error) {
	r := p.r
	r.mu.Lock()
	s, err := r.slotFor(p.i, false)
	if err != nil {
		r.mu.Unlock()
		return 0, err
	}
	r.used[p.i] = time.Now()
	f, base := r.f, int64(s)*r.pieceLen
	r.mu.Unlock()
	if f == nil {
		return 0, io.ErrUnexpectedEOF
	}
	n, err := f.ReadAt(b, base+off)
	if err == io.EOF && n == len(b) {
		err = nil
	}
	return n, err
}

func (p ringPiece) WriteAt(b []byte, off int64) (int, error) {
	r := p.r
	r.mu.Lock()
	s, err := r.slotFor(p.i, true)
	if err != nil {
		r.mu.Unlock()
		return 0, err
	}
	f, base := r.f, int64(s)*r.pieceLen
	r.mu.Unlock()
	return f.WriteAt(b, base+off)
}

func (p ringPiece) MarkComplete() error {
	r := p.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.slotOf[p.i]; ok {
		r.complete[p.i] = true
		r.used[p.i] = time.Now()
	}
	return nil
}

func (p ringPiece) MarkNotComplete() error {
	r := p.r
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.complete, p.i)
	return nil
}

func (p ringPiece) Completion() storage.Completion {
	r := p.r
	r.mu.Lock()
	defer r.mu.Unlock()
	return storage.Completion{Ok: true, Complete: r.complete[p.i]}
}

// spare is how many pieces the cache can take without touching data the player may still need:
// free slots plus finished pieces before piece `behind` (already played).
func (r *ringStore) spare(behind int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := int(r.maxSlots) - len(r.slotOf)
	for p := range r.slotOf {
		if p < behind && r.complete[p] && !r.pinned[p] {
			n++
		}
	}
	return n
}
