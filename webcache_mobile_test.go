//go:build mobile

package main

import (
	"bytes"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// webServer serves data in parts, each connection at most perConn bytes/s; every failEvery-th
// request breaks off halfway.
func webServer(t *testing.T, data []byte, perConn, failEvery int, conns *atomic.Int32, limit int32) *httptest.Server {
	var n, open atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c := open.Add(1); limit > 0 && c > limit {
			open.Add(-1)
			http.Error(w, "busy", 503)
			return
		} else if conns != nil && c > conns.Load() {
			conns.Store(c)
		}
		defer open.Add(-1)
		a, b, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-")
		from, _ := strconv.Atoi(a)
		to, _ := strconv.Atoi(b)
		to = min(to, len(data)-1)
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Range", "bytes "+strconv.Itoa(from)+"-"+strconv.Itoa(to)+"/"+strconv.Itoa(len(data)))
		w.Header().Set("Content-Length", strconv.Itoa(to-from+1))
		w.WriteHeader(206)
		body := data[from : to+1]
		if k := n.Add(1); failEvery > 0 && int(k)%failEvery == 0 {
			body = body[:len(body)/2]
		}
		for len(body) > 0 {
			c := min(len(body), perConn/20)
			if _, err := w.Write(body[:c]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			body = body[c:]
			time.Sleep(50 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func relayServer(t *testing.T, s *webStream) string {
	streamRoot = t.TempDir()
	mux := http.NewServeMux()
	mux.HandleFunc("/webrelay/{key}", serveRelay)
	srv := httptest.NewServer(mux)
	u := srv.URL + relayFor(s)
	t.Cleanup(func() { closeRelay(u); srv.Close(); streamRoot = "" })
	return u
}

func getRange(t *testing.T, u, rg string) ([]byte, int) {
	req, _ := http.NewRequest("GET", u, nil)
	if rg != "" {
		req.Header.Set("Range", rg)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b, resp.StatusCode
}

func testData(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(7)).Read(b)
	return b
}

// A server that gives each connection 2 MB/s: several connections must beat that, and the bytes
// must be right although every fifth answer breaks off.
func TestWebCacheParallelAndFlaky(t *testing.T) {
	data := testData(26<<20 + 12345)
	var conns atomic.Int32
	src := webServer(t, data, 2<<20, 5, &conns, 0)
	u := relayServer(t, &webStream{URL: src.URL + "/v.mp4"})
	t0 := time.Now()
	b, code := getRange(t, u, "")
	if code != 200 || !bytes.Equal(b, data) {
		t.Fatalf("code %d, %d bytes, equal %v", code, len(b), bytes.Equal(b, data))
	}
	if d := time.Since(t0); d > 9500*time.Millisecond || conns.Load() < 3 {
		t.Fatalf("took %s over %d connections", d, conns.Load())
	}
	// everything is here now: jumping around needs no network
	src.Close()
	for _, r := range [][2]int{{0, 99}, {5 << 20, 6<<20 + 17}, {len(data) - 500, len(data) - 1}} {
		b, code := getRange(t, u, "bytes="+strconv.Itoa(r[0])+"-"+strconv.Itoa(r[1]))
		if code != 206 || !bytes.Equal(b, data[r[0]:r[1]+1]) {
			t.Fatalf("range %v: code %d, %d bytes", r, code, len(b))
		}
	}
}

func TestWebCacheSeekAndTail(t *testing.T) {
	data := testData(40 << 20)
	src := webServer(t, data, 3<<20, 0, nil, 0)
	s := &webStream{URL: src.URL + "/v.mp4"}
	u := relayServer(t, s)
	if b, _ := getRange(t, u, "bytes=-1000"); !bytes.Equal(b, data[len(data)-1000:]) {
		t.Fatal("tail")
	}
	wcMu.Lock()
	c := wcs[s]
	wcMu.Unlock()
	if c.pos != 0 {
		t.Fatalf("a look at the end moved the loading to %d", c.pos)
	}
	t0 := time.Now()
	if b, _ := getRange(t, u, "bytes=20000000-20100000"); !bytes.Equal(b, data[20000000:20100001]) {
		t.Fatal("seek")
	}
	if d := time.Since(t0); d > 1500*time.Millisecond {
		t.Fatalf("a seek took %s", d)
	}
	time.Sleep(2200 * time.Millisecond)
	rate, ahead, flen, _, _ := c.health(0.5)
	if flen != int64(len(data)) || rate < 1<<20 || ahead < 2<<20 {
		t.Fatalf("health: rate %.0f ahead %d len %d", rate, ahead, flen)
	}
}

// One connection at a time only, the rest get 503.
func TestWebCacheOneConnectionServer(t *testing.T) {
	data := testData(4 << 20)
	src := webServer(t, data, 4<<20, 0, nil, 1)
	u := relayServer(t, &webStream{URL: src.URL + "/v.mp4"})
	if b, _ := getRange(t, u, ""); !bytes.Equal(b, data) {
		t.Fatal("wrong data")
	}
}

func TestWebCacheEvicts(t *testing.T) {
	data := testData(90 << 20)
	src := webServer(t, data, 200<<20, 0, nil, 0)
	s := &webStream{URL: src.URL + "/v.mp4"}
	u := relayServer(t, s)
	getRange(t, u, "bytes=0-10")
	wcMu.Lock()
	c := wcs[s]
	wcMu.Unlock()
	c.mu.Lock()
	c.budget = 48 << 20
	c.mu.Unlock()
	if b, _ := getRange(t, u, ""); !bytes.Equal(b, data) {
		t.Fatal("wrong data")
	}
	c.mu.Lock()
	kept := c.stored
	c.mu.Unlock()
	if kept > 60<<20 {
		t.Fatalf("kept %d MB of a 48 MB share", kept>>20)
	}
	if b, _ := getRange(t, u, "bytes=100-2000000"); !bytes.Equal(b, data[100:2000001]) {
		t.Fatal("going back to a freed part")
	}
}

func TestWebNoRanges(t *testing.T) {
	data := testData(300000)
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(data) }))
	defer src.Close()
	u := relayServer(t, &webStream{URL: src.URL + "/v.mp4"})
	if b, code := getRange(t, u, ""); code != 200 || !bytes.Equal(b, data) {
		t.Fatalf("plain relay: %d, %d bytes", code, len(b))
	}
}

func TestAutoHeight(t *testing.T) {
	defer netSpeed.Store(0)
	qs := []webQuality{{Height: 1080}, {Height: 720}, {Height: 480}, {Height: 240}}
	s := &webStream{Quals: qs}
	for speed, want := range map[int64]int{20 << 10: 240, 220 << 10: 480, 500 << 10: 720, 3 << 20: 1080} {
		netSpeed.Store(speed)
		if h := pickAutoHeight(s, qs); h != want {
			t.Errorf("%d KB/s: %d, want %d", speed>>10, h, want)
		}
	}
}

func TestFastDownload(t *testing.T) {
	data := testData(13<<20 + 77)
	src := webServer(t, data, 3<<20, 4, nil, 0)
	dir := t.TempDir()
	d := &WebDownload{}
	ok, err := fastDownload(t.Context(), d, &webStream{URL: src.URL + "/v.mp4"}, dir+"/clip.mp4")
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if b, _ := os.ReadFile(dir + "/clip.mp4"); !bytes.Equal(b, data) || d.Path != dir+"/clip.mp4" || d.Progress != 1 {
		t.Fatalf("wrong file: %d bytes, %+v", len(b), d)
	}
	ok, err = fastDownload(t.Context(), d, &webStream{URL: src.URL + "/v.mp4"}, dir+"/clip.mp4")
	if !ok || err != nil || d.Path != dir+"/clip (2).mp4" {
		t.Fatal("must not replace a file", ok, err, d.Path)
	}
	if es, _ := os.ReadDir(dir); len(es) != 2 {
		t.Fatalf("left over: %v", es)
	}
}
