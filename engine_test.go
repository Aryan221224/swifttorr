package main

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// seeder creates a loopback seeder with a random file and returns the .torrent bytes and its address.
func seeder(t *testing.T, size int, name string) ([]byte, []byte, string) {
	dir := t.TempDir()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 64 << 10}
	if err := info.BuildFromFilePath(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	ib, _ := bencodeMarshal(info)
	mi := metainfo.MetaInfo{InfoBytes: ib}
	var buf bytes.Buffer
	_ = mi.Write(&buf)

	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dir
	cfg.NoDHT = true
	cfg.NoDefaultPortForwarding = true
	cfg.DisableIPv6 = true
	cfg.Seed = true
	cfg.ListenPort = 0
	cfg.DefaultStorage = storage.NewFile(dir)
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	tt, err := cl.AddTorrent(&mi)
	if err != nil {
		t.Fatal(err)
	}
	tt.VerifyData()
	<-tt.GotInfo()
	return buf.Bytes(), data, net.JoinHostPort("127.0.0.1", itoa(cl.LocalPort()))
}

func itoa(n int) string {
	return string(bytes.TrimSpace([]byte(func() string { b, _ := bytesItoa(n); return b }())))
}

func newMgr(t *testing.T) *Manager {
	cfg := t.TempDir()
	// preset a download dir inside temp
	st := `{"settings":{"downloadDir":"` + filepath.ToSlash(filepath.Join(cfg, "dl")) + `","maxActive":2,"listenPort":1,"seedAfter":true,"maxConns":50}}`
	_ = os.WriteFile(filepath.Join(cfg, "state.json"), []byte(st), 0o644)
	m, err := NewManager(cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func waitFor(t *testing.T, what string, d time.Duration, f func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if f() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestDownloadFromPeer(t *testing.T) {
	tb, data, addr := seeder(t, 1<<20, "sample.bin")
	m := newMgr(t)
	hash, err := m.AddTorrentBytes(tb)
	if err != nil {
		t.Fatal(err)
	}
	it := m.items[hash]
	it.t.AddPeers([]torrent.PeerInfo{{Addr: mustAddr(addr), Trusted: true}})
	waitFor(t, "completion", 30*time.Second, func() bool {
		s := m.State()
		return len(s.Torrents) == 1 && s.Torrents[0].Progress >= 0.999
	})
	got, err := os.ReadFile(filepath.Join(m.DownloadDir(), "sample.bin"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded data mismatch: err=%v len=%d", err, len(got))
	}
	waitFor(t, "seeding state", 5*time.Second, func() bool { return m.State().Torrents[0].State == "seeding" })
	_, _, _, fin := m.Pulse()
	if len(fin) != 1 {
		t.Fatalf("expected one finish event, got %v", fin)
	}
	// duplicate add must be reported, not create a second entry
	if _, err := m.AddTorrentBytes(tb); err == nil || err.Error() != "already added" {
		t.Fatalf("expected already added, got %v", err)
	}
	// remove with files
	if err := m.Remove(hash, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.DownloadDir(), "sample.bin")); !os.IsNotExist(err) {
		t.Fatalf("file should be deleted: %v", err)
	}
}

func TestFileSelectionPauseSequentialStream(t *testing.T) {
	tb, data, addr := seeder(t, 2<<20, "movie.mp4")
	m := newMgr(t)
	hash, _ := m.AddTorrentBytes(tb)
	it := m.items[hash]
	_ = m.SetSequential(hash, true)
	_ = m.SetPaused(hash, true)
	it.t.AddPeers([]torrent.PeerInfo{{Addr: mustAddr(addr), Trusted: true}})
	time.Sleep(2500 * time.Millisecond)
	if p := m.State().Torrents[0]; p.State != "paused" || p.Done != 0 {
		t.Fatalf("paused torrent should not download: %+v", p)
	}
	// stream through the HTTP API with range request while paused (stream resumes it)
	srv := &Server{m: m, token: "tok0123456789tok0123456789tok01"}
	h := srv.Handler()
	req := httptest.NewRequest("GET", "http://127.0.0.1:7676/stream/"+hash+"/0", nil)
	req.Header.Set("X-Token", srv.token)
	req.Header.Set("Range", "bytes=1000000-1000999")
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { h.ServeHTTP(rr, req); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("stream range timed out")
	}
	if rr.Code != 206 {
		t.Fatalf("want 206 got %d", rr.Code)
	}
	body, _ := io.ReadAll(rr.Body)
	if !bytes.Equal(body, data[1000000:1001000]) {
		first := -1
		for i := range body {
			if i < 1000 && body[i] != data[1000000+i] {
				first = i
				break
			}
		}
		t.Fatalf("streamed bytes differ: len=%d firstdiff=%d hdr=%v", len(body), first, rr.Header())
	}
}

// /stream/<hash>/best waits for metadata, picks the main video, turns on sequential and serves it.
func TestStreamBest(t *testing.T) {
	tb, data, addr := seeder(t, 2<<20, "movie.mkv")
	m := newMgr(t)
	hash, _ := m.AddTorrentBytes(tb)
	m.items[hash].t.AddPeers([]torrent.PeerInfo{{Addr: mustAddr(addr), Trusted: true}})
	srv := &Server{m: m, token: "tok0123456789tok0123456789tok01"}
	req := httptest.NewRequest("GET", "http://127.0.0.1:7676/stream/"+hash+"/best", nil)
	req.Header.Set("X-Token", srv.token)
	req.Header.Set("Range", "bytes=500000-500499")
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { srv.Handler().ServeHTTP(rr, req); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("stream/best timed out")
	}
	if rr.Code != 206 {
		t.Fatalf("want 206 got %d: %s", rr.Code, rr.Body.String())
	}
	body, _ := io.ReadAll(rr.Body)
	if !bytes.Equal(body, data[500000:500500]) {
		t.Fatal("streamed bytes differ")
	}
	if !m.items[hash].Sequential {
		t.Fatal("best-stream should enable sequential download")
	}
	// unknown torrent / no video
	if _, err := m.PickMedia("0000000000000000000000000000000000000000", time.Second); err == nil {
		t.Fatal("expected error for unknown torrent")
	}
}

// Stream-only torrents fetch just what the player reads and are deleted once playback stops.
func TestStreamOnlyFetchesLittleAndCleansUp(t *testing.T) {
	tb, data, addr := seeder(t, 64<<20, "movie.mkv")
	m := newMgr(t)
	magnet := "magnet:?xt=urn:btih:" + func() string { mi, _ := metainfo.Load(bytes.NewReader(tb)); return mi.HashInfoBytes().HexString() }()
	hash, err := m.AddStream(magnet)
	if err != nil {
		t.Fatal(err)
	}
	it := m.items[hash]
	if !it.StreamOnly || it.Sequential {
		t.Fatalf("stream-only flags wrong: %+v", it.saved)
	}
	// metadata comes from the peer; then range-read a little of the middle of the file
	it.t.AddPeers([]torrent.PeerInfo{{Addr: mustAddr(addr), Trusted: true}})
	srv := &Server{m: m, token: "tok0123456789tok0123456789tok01"}
	req := httptest.NewRequest("GET", "http://127.0.0.1:7676/stream/"+hash+"/best", nil)
	req.Header.Set("X-Token", srv.token)
	req.Header.Set("Range", "bytes=50000000-50000999")
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { srv.Handler().ServeHTTP(rr, req); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("stream timed out")
	}
	body, _ := io.ReadAll(rr.Body)
	if rr.Code != 206 || !bytes.Equal(body, data[50000000:50001000]) {
		t.Fatalf("bad stream: %d", rr.Code)
	}
	time.Sleep(2 * time.Second)
	m.mu.Lock()
	var got int64
	for _, f := range it.t.Files() {
		got += f.BytesCompleted()
	}
	m.mu.Unlock()
	if got >= int64(len(data))/2 {
		t.Fatalf("stream-only fetched %d of %d bytes: should only read what is played", got, len(data))
	}
	// playback over: after the idle grace the torrent and its data go away
	old := streamIdleGrace
	streamIdleGrace = 500 * time.Millisecond
	defer func() { streamIdleGrace = old }()
	m.mu.Lock()
	it.streamTil = time.Now().Add(-time.Hour)
	m.mu.Unlock()
	waitFor(t, "stream-only torrent removed", 15*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return len(m.items) == 0
	})
}

func TestAPIGuards(t *testing.T) {
	m := newMgr(t)
	srv := &Server{m: m, token: "tok0123456789tok0123456789tok01", show: func() {}, quit: func() {}}
	h := srv.Handler()
	do := func(host, tok, path string) int {
		req := httptest.NewRequest("GET", "http://"+host+path, nil)
		req.Host = host
		if tok != "" {
			req.Header.Set("X-Token", tok)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr.Code
	}
	if c := do("127.0.0.1:7676", "", "/api/state"); c != 401 {
		t.Fatalf("no token: %d", c)
	}
	if c := do("127.0.0.1:7676", "wrong", "/api/state"); c != 401 {
		t.Fatalf("bad token: %d", c)
	}
	if c := do("evil.example.com:7676", srv.token, "/api/state"); c != 403 {
		t.Fatalf("rebinding host: %d", c)
	}
	if c := do("127.0.0.1:7676", srv.token, "/api/state"); c != 200 {
		t.Fatalf("good: %d", c)
	}
	if c := do("127.0.0.1:7676", "", "/"); c != 200 {
		t.Fatalf("index: %d", c)
	}
	// magnet add through API
	req := httptest.NewRequest("POST", "http://127.0.0.1:7676/api/add", bytes.NewBufferString(`{"URI":"magnet:?xt=urn:btih:c12fe1c06bba254a9dc9f519b335aa7c1367a88a&dn=ubuntu"}`))
	req.Header.Set("X-Token", srv.token)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("add magnet: %d %s", rr.Code, rr.Body.String())
	}
	s := m.State()
	if len(s.Torrents) != 1 || s.Torrents[0].State != "metadata" || s.Torrents[0].Name != "ubuntu" {
		t.Fatalf("bad state after magnet: %+v", s.Torrents)
	}
	// persistence round-trip
	m.mu.Lock()
	m.saveLocked()
	m.mu.Unlock()
	b, _ := os.ReadFile(filepath.Join(m.cfgDir, "state.json"))
	if !bytes.Contains(b, []byte("c12fe1c06bba254a9dc9f519b335aa7c1367a88a")) {
		t.Fatal("state not persisted")
	}
	_ = http.StatusOK
}

func TestParseTrackers(t *testing.T) {
	in := "udp://a.example:80/announce\n\nhttp://b.example/announce\nudp://a.example:80/announce\nnot-a-tracker\nhttps://c.example/announce\n"
	got := parseTrackers([]byte(in))
	if len(got) != 3 || got[0] != "udp://a.example:80/announce" || got[2] != "https://c.example/announce" {
		t.Fatalf("parseTrackers = %v", got)
	}
}

// Playing and downloading are separate: pressing Download on a torrent that is only being
// streamed turns it into a normal, kept download of the whole file.
func TestDownloadAfterStreamKeepsFullFile(t *testing.T) {
	tb, data, addr := seeder(t, 4<<20, "film.mkv")
	m := newMgr(t)
	mi, _ := metainfo.Load(bytes.NewReader(tb))
	magnet := "magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString()
	hash, err := m.AddStream(magnet)
	if err != nil {
		t.Fatal(err)
	}
	m.items[hash].t.AddPeers([]torrent.PeerInfo{{Addr: mustAddr(addr), Trusted: true}})
	waitFor(t, "metadata", 15*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.items[hash].t.Info() != nil
	})
	h2, err := m.AddURL(magnet) // the Download button
	if err != nil || h2 != hash {
		t.Fatalf("download after stream: %v %v", h2, err)
	}
	m.mu.Lock()
	it := m.items[hash]
	stream := it.StreamOnly
	m.mu.Unlock()
	if stream {
		t.Fatal("still stream-only after Download")
	}
	it.t.AddPeers([]torrent.PeerInfo{{Addr: mustAddr(addr), Trusted: true}})
	waitFor(t, "full download", 30*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return it.t.BytesMissing() == 0
	})
	got, err := os.ReadFile(filepath.Join(m.set.DownloadDir, "film.mkv"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file wrong: %v", err)
	}
	// and it is not cleaned up like a stream
	old := streamIdleGrace
	streamIdleGrace = 200 * time.Millisecond
	defer func() { streamIdleGrace = old }()
	time.Sleep(3 * time.Second)
	m.mu.Lock()
	_, kept := m.items[hash]
	m.mu.Unlock()
	if !kept {
		t.Fatal("a real download was removed like a stream")
	}
}

// Playing keeps disk use to the rolling cache: a file several times bigger than the cache
// streams correctly from start to end while the cache file never grows past its size.
func TestStreamUsesBoundedCache(t *testing.T) {
	old := minStreamCache
	minStreamCache = 1 << 20
	defer func() { minStreamCache = old }()
	tb, data, addr := seeder(t, 12<<20, "remux.mkv")
	m := newMgr(t)
	m.set.StreamCacheMB = 2 // 2 MB cache for a 12 MB file
	mi, _ := metainfo.Load(bytes.NewReader(tb))
	hash, err := m.AddStream("magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString())
	if err != nil {
		t.Fatal(err)
	}
	it := m.items[hash]
	it.t.AddPeers([]torrent.PeerInfo{{Addr: mustAddr(addr), Trusted: true}})
	waitFor(t, "metadata", 15*time.Second, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return it.t.Info() != nil })
	rd, _, err := m.StreamFile(hash, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	cacheFile := filepath.Join(streamCacheDir(it.Dir, hash), "cache.bin")
	var maxCache int64
	got := make([]byte, 0, len(data))
	buf := make([]byte, 256<<10)
	deadline := time.Now().Add(60 * time.Second)
	for len(got) < len(data) && time.Now().Before(deadline) {
		n, err := rd.Read(buf)
		got = append(got, buf[:n]...)
		if st, e := os.Stat(cacheFile); e == nil {
			maxCache = max(maxCache, st.Size())
		}
		if err != nil {
			break
		}
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("streamed %d of %d bytes, content match %v", len(got), len(data), bytes.Equal(got, data[:len(got)]))
	}
	// the cache may grow by a few slots while pieces are still in flight, never to the file size
	if maxCache == 0 || maxCache > 4<<20 {
		t.Fatalf("cache grew to %d bytes for a %d byte file with a 2 MB cache", maxCache, len(data))
	}
	t.Logf("12 MB streamed through a cache of at most %d KB", maxCache>>10)
	// seeking back to a part that was recycled fetches it again
	if _, err := rd.Seek(4<<20, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	back := make([]byte, 1<<20)
	if _, err := io.ReadFull(rd, back); err != nil || !bytes.Equal(back, data[4<<20:5<<20]) {
		t.Fatalf("seek back after recycling: %v", err)
	}
}
