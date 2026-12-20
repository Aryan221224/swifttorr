package main

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/types"
)

// Timeline peek (preview frames on the seek bar) reads the stream through its own connections,
// marked ?peek=1 or ?peek=2 on the stream URL:
//
//   - peek=1, a frame for where the viewer is pointing: read at once, but with a small readahead
//     and none of the player machinery (no playhead tiers, no request cancelling, no seek
//     detection), so it never disturbs what is playing.
//   - peek=2, a storyboard frame taken in the background: it only reads pieces that are already
//     downloaded. A missing piece is requested at High priority, which ranks below everything the
//     player asks for, so storyboard frames only use bandwidth playback doesn't need.

// peekCacheDir holds the timeline-peek frames saved per video (<config>/thumbs).
var peekCacheDir string

const (
	peekReadahead     = 4 << 20
	storyboardTimeout = 3 * time.Minute
)

// tuneForPeek replaces the player's deep readahead on a peek reader.
func tuneForPeek(r torrent.Reader, mode int) {
	ra := int64(peekReadahead)
	if mode == 2 {
		ra = 0 // only the piece being read; pieces are fetched by gateReader at High
	}
	r.SetResponsive()
	r.SetReadaheadFunc(func(torrent.ReadaheadContext) int64 { return ra })
}

// gateReader serves a storyboard peek: before reading from a piece it makes sure the piece is
// complete, asking for it at High priority and waiting for it.
type gateReader struct {
	torrent.Reader
	room   func() bool // whether the rolling cache has room for another storyboard piece
	ctx    context.Context
	t      *torrent.Torrent
	f      *torrent.File
	off    int64
	raised map[int]bool
}

func newGateReader(ctx context.Context, r torrent.Reader, t *torrent.Torrent, f *torrent.File, room func() bool) *gateReader {
	return &gateReader{Reader: r, ctx: ctx, t: t, f: f, room: room, raised: map[int]bool{}}
}

// errNoRoom tells the storyboard to wait: fetching more would push out video the player needs.
var errNoRoom = errors.New("storyboard: stream cache is full of video still to play")

func (g *gateReader) Seek(off int64, whence int) (int64, error) {
	n, err := g.Reader.Seek(off, whence)
	if err == nil {
		g.off = n
	}
	return n, err
}

func (g *gateReader) Read(p []byte) (int, error) {
	if g.off >= g.f.Length() {
		return 0, io.EOF
	}
	pl := g.t.Info().PieceLength
	abs := g.f.Offset() + g.off
	pi := int(abs / pl)
	if !g.t.PieceState(pi).Complete {
		if !g.raised[pi] {
			if g.room != nil && !g.room() {
				return 0, errNoRoom
			}
			g.raised[pi] = true
			g.t.Piece(pi).SetPriority(types.PiecePriorityHigh)
		}
		deadline := time.Now().Add(storyboardTimeout)
		for !g.t.PieceState(pi).Complete {
			if time.Now().After(deadline) {
				return 0, errors.New("storyboard: piece not downloaded in time")
			}
			select {
			case <-g.ctx.Done():
				return 0, g.ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	// stay inside the complete piece
	if end := int64(pi+1)*pl - abs; int64(len(p)) > end {
		p = p[:end]
	}
	n, err := g.Reader.Read(p)
	g.off += int64(n)
	return n, err
}

// release drops the priorities this reader raised.
func (g *gateReader) release() {
	for pi := range g.raised {
		if !g.t.PieceState(pi).Complete {
			g.t.Piece(pi).SetPriority(types.PiecePriorityNone)
		}
	}
}

// storyboardRoom reports whether a stream-only torrent's cache can take a storyboard piece
// without evicting video ahead of the player. Downloads (no rolling cache) always can.
func (m *Manager) storyboardRoom(hash string) bool {
	m.mu.Lock()
	it, err := m.get(hash)
	var ring *ringStore
	behind := 0
	if err == nil {
		ring = it.ring
		if it.hotSet {
			behind = it.hotLo - 2
		}
	}
	m.mu.Unlock()
	if err != nil {
		return false
	}
	if ring == nil {
		return true
	}
	return ring.spare(behind) >= 3
}
