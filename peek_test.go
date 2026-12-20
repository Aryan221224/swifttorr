package main

import (
	"bytes"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/types"
)

// Peek connections (timeline preview frames) serve the right bytes from anywhere in the file,
// both the immediate kind (peek=1) and the storyboard kind that waits for pieces (peek=2).
func TestPeekStreams(t *testing.T) {
	tb, data, addr := seeder(t, 64<<20, "movie.mkv")
	m := newMgr(t)
	mi, _ := metainfo.Load(bytes.NewReader(tb))
	hash, err := m.AddStream("magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString())
	if err != nil {
		t.Fatal(err)
	}
	m.items[hash].t.AddPeers([]torrent.PeerInfo{{Addr: mustAddr(addr), Trusted: true}})
	srv := &Server{m: m, token: "tok0123456789tok0123456789tok01"}
	for _, c := range []struct {
		peek string
		at   int
	}{{"1", 30_000_000}, {"2", 52_000_000}} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:7676/stream/"+hash+"/best?peek="+c.peek, nil)
		req.Header.Set("X-Token", srv.token)
		req.Header.Set("Range", "bytes="+itoa(c.at)+"-"+itoa(c.at+99_999))
		rr := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { srv.Handler().ServeHTTP(rr, req); close(done) }()
		select {
		case <-done:
		case <-time.After(60 * time.Second):
			t.Fatalf("peek=%s timed out", c.peek)
		}
		body, _ := io.ReadAll(rr.Body)
		if rr.Code != 206 || !bytes.Equal(body, data[c.at:c.at+100_000]) {
			t.Fatalf("peek=%s: status %d, %d bytes, content ok=%v", c.peek, rr.Code, len(body), bytes.Equal(body, data[c.at:c.at+100_000]))
		}
	}
	// a peek connection is not a player: it must not register a playhead (seek detection)
	m.mu.Lock()
	set := m.items[hash].hotSet
	m.mu.Unlock()
	if set {
		t.Fatal("peek connection was treated as the player")
	}
}

// CancelRequestsBelow drops requests for unwanted pieces and keeps the torrent able to download.
func TestCancelRequestsBelow(t *testing.T) {
	tb, data, addr := seeder(t, 32<<20, "movie.mkv")
	m := newMgr(t)
	mi, _ := metainfo.Load(bytes.NewReader(tb))
	hash, err := m.AddStream("magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString())
	if err != nil {
		t.Fatal(err)
	}
	tor := m.items[hash].t
	tor.AddPeers([]torrent.PeerInfo{{Addr: mustAddr(addr), Trusted: true}})
	select {
	case <-tor.GotInfo():
	case <-time.After(30 * time.Second):
		t.Fatal("no metadata")
	}
	tor.CancelRequestsBelow(types.PiecePriorityNext) // nothing wanted yet: harmless
	rd, _, err := m.StreamFile(hash, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	for i := 0; i < 5; i++ { // cancel repeatedly while reading: reads must still complete
		tor.CancelRequestsBelow(types.PiecePriorityNext)
	}
	if _, err := rd.Seek(20_000_000, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1_000_000)
	if _, err := io.ReadFull(rd, buf); err != nil || !bytes.Equal(buf, data[20_000_000:21_000_000]) {
		t.Fatalf("read after cancels failed: %v", err)
	}
}
