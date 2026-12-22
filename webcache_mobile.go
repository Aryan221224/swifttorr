//go:build android || mobile

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// Web videos on a slow or shaky connection. The player reads a progressive web video through
// the relay (webproxy.go); here the relay loads it ahead of the player into a temporary file, over
// several connections once the start is safe (many video servers limit each connection), retries
// by itself, and keeps what it has: going back needs no new download, and a gap in the network is
// bridged by what is loaded. It also measures, so the player can wait ahead once or take a smaller
// quality instead of stopping again and again (health, autoHeight).

const (
	wcSeg     = 512 << 10
	wcMaxDisk = 512 << 20
	wcMobile  = 48 << 20 // ahead on mobile data: enough for a tunnel, little wasted when closed
	wcBehind  = 24 << 20
)

type wcSegment struct {
	have int32 // bytes loaded from its start
	busy bool
	done bool
}

type webCache struct {
	s      *webStream
	size   int64
	ctype  string
	f      *os.File
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	cond    *sync.Cond
	seg     []wcSegment
	pos     int64 // where the player reads
	wants   map[int]int
	active  int
	maxConn int
	conns   int // connections in use while little is in reserve (see climbLocked)
	trial   float64
	resting int
	budget  int64
	stored  int64
	fails   int
	err     error
	closed  bool

	got  atomic.Int64
	rate atomic.Int64 // bytes/s, smoothed
}

var (
	wcMu   sync.Mutex
	wcs    = map[*webStream]*webCache{}
	wcSkip = map[*webStream]bool{}  // servers that can't send parts: the plain relay
	wcWarm = map[string]*webCache{} // by address: loaded while measuring, waiting for the player

	netSpeed   atomic.Int64 // the last measured download speed, bytes/s (0: not known)
	yieldUntil atomic.Int64 // unix seconds: other downloads make room for the video till then
)

func streamFirst() bool { return time.Now().Unix() < yieldUntil.Load() }

func init() {
	relayServe = serveCached
	webHealth = func(s *webStream) streamHealth {
		return func(frac float64) (float64, int64, int64, bool, int64) {
			wcMu.Lock()
			c := wcs[s]
			wcMu.Unlock()
			if c == nil {
				return 0, 0, 0, false, 0
			}
			return c.health(frac)
		}
	}
	autoHeight = pickAutoHeight
}

func webReq(ctx context.Context, s *webStream, from, to int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	if s.Cookies != "" {
		req.Header.Set("Cookie", s.Cookies)
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to))
	return relayClient.Do(req)
}

// openCache starts loading s (once); nil when its server doesn't send parts of a file.
func openCache(ctx context.Context, s *webStream) (*webCache, error) {
	wcMu.Lock()
	if c := wcs[s]; c != nil {
		wcMu.Unlock()
		return c, nil
	}
	if c := wcWarm[s.URL]; c != nil {
		delete(wcWarm, s.URL)
		wcs[s] = c
		wcMu.Unlock()
		return c, nil
	}
	skip := wcSkip[s]
	wcMu.Unlock()
	if skip || streamRoot == "" {
		return nil, nil
	}
	cctx, cancel := context.WithCancel(context.Background())
	stop := context.AfterFunc(ctx, cancel) // the player gave up while we were still asking
	resp, err := webReq(cctx, s, 0, wcSeg-1)
	for n := 1; n <= 5 && cctx.Err() == nil && (err != nil || resp.StatusCode >= 500 || resp.StatusCode == 429); n++ {
		if err == nil {
			resp.Body.Close()
		}
		select { // a break in the network, or a busy server: the player waits a little longer
		case <-cctx.Done():
		case <-time.After(time.Duration(n) * 500 * time.Millisecond):
		}
		resp, err = webReq(cctx, s, 0, wcSeg-1)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	size := int64(-1)
	if i := strings.LastIndex(resp.Header.Get("Content-Range"), "/"); i >= 0 {
		size, _ = strconv.ParseInt(resp.Header.Get("Content-Range")[i+1:], 10, 64)
	}
	if resp.StatusCode != 206 || size <= 0 {
		resp.Body.Close()
		cancel()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("the video server answered HTTP %d", resp.StatusCode)
		}
		wcMu.Lock()
		wcSkip[s] = true
		wcMu.Unlock()
		return nil, nil
	}
	f, err := os.CreateTemp(streamRoot, "web-*.tmp")
	if err != nil {
		resp.Body.Close()
		cancel()
		return nil, nil
	}
	_ = os.Remove(f.Name()) // the open file lives on; it can't be left behind
	budget := int64(wcMaxDisk)
	if fr := freeDisk(filepath.Dir(f.Name())); fr >= 0 {
		budget = min(budget, max(fr-(400<<20), 64<<20))
	}
	c := &webCache{s: s, size: size, ctype: resp.Header.Get("Content-Type"), f: f, ctx: cctx, cancel: cancel,
		seg: make([]wcSegment, (size+wcSeg-1)/wcSeg), wants: map[int]int{}, maxConn: 6, conns: 4, budget: budget}
	c.cond = sync.NewCond(&c.mu)
	if !stop() {
		resp.Body.Close()
		f.Close()
		return nil, context.Canceled
	}
	wcMu.Lock()
	if o := wcs[s]; o != nil {
		wcMu.Unlock()
		resp.Body.Close()
		cancel()
		f.Close()
		return o, nil
	}
	wcs[s] = c
	wcMu.Unlock()
	c.seg[0].busy = true
	c.active = 1
	go c.load(0, resp)
	go c.watch()
	return c, nil
}

func closeCache(s *webStream) {
	wcMu.Lock()
	c := wcs[s]
	delete(wcs, s)
	delete(wcSkip, s)
	wcMu.Unlock()
	if c != nil {
		c.close()
	}
}

func (c *webCache) close() {
	c.cancel()
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
	_ = c.f.Close()
}

// closeRelay ends the relay a player used.
func closeRelay(u string) {
	i := strings.Index(u, "/webrelay/")
	if i < 0 {
		return
	}
	key, _, _ := strings.Cut(u[i+len("/webrelay/"):], "?")
	relayMu.Lock()
	s := relays[key]
	delete(relays, key)
	relayMu.Unlock()
	if s != nil {
		closeCache(s)
	}
}

func (c *webCache) segLen(i int) int64 { return min(wcSeg, c.size-int64(i)*wcSeg) }

// aheadLocked counts the bytes loaded without a gap from pos on.
func (c *webCache) aheadLocked(pos int64) int64 {
	if pos >= c.size {
		return 0
	}
	i := int(pos / wcSeg)
	n := -(pos % wcSeg)
	for ; i < len(c.seg); i++ {
		n += int64(c.seg[i].have)
		if !c.seg[i].done {
			break
		}
	}
	return max(n, 0)
}

// next picks what to load now: first what a reader is waiting for, then onwards from the player.
func (c *webCache) nextLocked() int {
	conns := min(c.conns, c.maxConn)
	for i := range c.wants {
		if !c.seg[i].busy && !c.seg[i].done && c.active < conns+1 {
			return i
		}
	}
	if c.active >= conns {
		return -1
	}
	limit := c.budget * 7 / 10
	if metered.Load() {
		limit = min(limit, wcMobile)
	}
	first := int(c.pos / wcSeg)
	last := min(int((c.pos+limit)/wcSeg), len(c.seg)-1)
	for i := first; i <= last; i++ {
		if !c.seg[i].busy && !c.seg[i].done {
			return i
		}
	}
	return -1
}

// climbLocked finds how many connections a hungry player should use. On a slow line few are best:
// the piece being waited for gets most of it. Where the server (or a VPN) limits each connection,
// more are faster. So one more is tried now and then, and kept if it brings at least 15% more.
func (c *webCache) climbLocked(rate float64) {
	switch {
	case c.aheadLocked(c.pos) >= 6<<20 || rate <= 0:
		c.trial = 0
	case c.trial > 0:
		if rate < c.trial*1.15 {
			c.conns--
			c.resting = 10
		}
		c.trial = 0
	case c.resting > 0:
		c.resting--
	case c.conns < 6 && c.active >= min(c.conns, c.maxConn):
		c.trial = rate
		c.conns++
	}
}

func (c *webCache) fillLocked() {
	for c.err == nil && !c.closed {
		i := c.nextLocked()
		if i < 0 {
			return
		}
		c.seg[i].busy = true
		c.active++
		go c.load(i, nil)
	}
}

// load fetches segment i (from where an earlier try stopped), then hands over to the next.
func (c *webCache) load(i int, resp *http.Response) {
	err := c.fetch(i, resp)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seg[i].busy = false
	c.active--
	if c.closed || c.ctx.Err() != nil {
		return
	}
	if err == nil {
		c.seg[i].done = true
		c.fails = 0
		c.stored += c.segLen(i)
		c.evictLocked()
	} else {
		c.fails++
		var he httpErr
		wait := min(time.Duration(c.fails)*400*time.Millisecond, 4*time.Second)
		if errors.As(err, &he) {
			if he == 429 || he == 503 || c.maxConn > 1 { // too many connections for this server
				c.maxConn = 1
				wait = 1500 * time.Millisecond
			} else if c.fails >= 5 {
				c.err = err
			}
		}
		if c.fails >= 40 { // minutes without a byte
			c.err = err
		}
		if c.err != nil {
			log.Printf("web stream: %v", c.err)
			c.cond.Broadcast()
			return
		}
		time.AfterFunc(wait, func() { c.mu.Lock(); c.fillLocked(); c.mu.Unlock() })
		return
	}
	c.fillLocked()
	c.cond.Broadcast()
}

type httpErr int

func (e httpErr) Error() string { return "the video server answered HTTP " + strconv.Itoa(int(e)) }

func (c *webCache) fetch(i int, resp *http.Response) error {
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	idle := time.AfterFunc(20*time.Second, cancel) // a connection that hangs is replaced
	defer idle.Stop()
	base := int64(i) * wcSeg
	want := c.segLen(i)
	c.mu.Lock()
	at := int64(c.seg[i].have)
	c.mu.Unlock()
	if at >= want {
		return nil
	}
	if resp == nil {
		var err error
		if resp, err = webReq(ctx, c.s, base+at, base+want-1); err != nil {
			return err
		}
	} else {
		body := resp.Body
		defer context.AfterFunc(ctx, func() { body.Close() })()
	}
	defer resp.Body.Close()
	if resp.StatusCode != 206 {
		return httpErr(resp.StatusCode)
	}
	buf := make([]byte, 32<<10)
	for at < want {
		n, err := resp.Body.Read(buf[:min(int64(len(buf)), want-at)])
		if n > 0 {
			idle.Reset(12 * time.Second)
			if _, werr := c.f.WriteAt(buf[:n], base+at); werr != nil {
				return werr
			}
			at += int64(n)
			c.got.Add(int64(n))
			c.mu.Lock()
			c.seg[i].have = int32(at)
			c.cond.Broadcast()
			c.mu.Unlock()
		}
		if err != nil && at < want {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return err
		}
	}
	return nil
}

// evictLocked frees what is far behind the player when the file is bigger than its share of disk.
func (c *webCache) evictLocked() {
	for i := 0; c.stored > c.budget && int64(i+1)*wcSeg < c.pos-wcBehind; i++ {
		s := &c.seg[i]
		if !s.done || s.busy {
			continue
		}
		if unix.Fallocate(int(c.f.Fd()), unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, int64(i)*wcSeg, c.segLen(i)) != nil {
			c.budget = c.stored + wcSeg // can't free parts of a file here: keep it all
			return
		}
		c.stored -= c.segLen(i)
		*s = wcSegment{}
	}
}

// watch measures the speed and wakes the readers now and then.
func (c *webCache) watch() {
	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	last, two, n := int64(0), int64(0), 0
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tk.C:
		}
		g := c.got.Load()
		d := g - last
		last = g
		c.mu.Lock()
		busy := c.active > 0
		if two += d; n%2 == 1 {
			c.climbLocked(float64(two) / 2)
			two = 0
		}
		c.fillLocked()
		c.cond.Broadcast()
		c.mu.Unlock()
		if !busy && d == 0 {
			continue // everything wanted is here: the speed stays what it was
		}
		if n++; n == 1 {
			c.rate.Store(d)
		} else {
			c.rate.Store((c.rate.Load()*7 + d*3) / 10)
		}
		if n >= 3 {
			netSpeed.Store(c.rate.Load())
		}
	}
}

// read copies what is loaded at off, waiting for the first byte. player: this is the player's own
// connection, which the loading follows (not a preview frame's).
func (c *webCache) read(ctx context.Context, p []byte, off int64, player bool) (int, error) {
	i := int(off / wcSeg)
	in := off % wcSeg
	c.mu.Lock()
	if player {
		c.pos = off
	}
	defer c.mu.Unlock()
	if int64(c.seg[i].have) <= in {
		c.wants[i]++
		defer func() {
			if c.wants[i]--; c.wants[i] <= 0 {
				delete(c.wants, i)
			}
		}()
	}
	c.fillLocked()
	for int64(c.seg[i].have) <= in {
		if c.closed {
			return 0, io.ErrClosedPipe
		}
		if c.err != nil {
			return 0, c.err
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		c.cond.Wait()
	}
	n := min(int64(len(p)), int64(c.seg[i].have)-in)
	return c.f.ReadAt(p[:n], off)
}

func (c *webCache) health(frac float64) (float64, int64, int64, bool, int64) {
	pos := int64(min(max(frac, 0), 1) * float64(c.size))
	c.mu.Lock()
	a := max(c.aheadLocked(pos), c.aheadLocked(c.pos)+c.pos-pos)
	limit := c.budget * 7 / 10
	c.mu.Unlock()
	if metered.Load() {
		limit = min(limit, wcMobile)
	}
	a = min(max(a, 0), c.size-pos)
	return float64(c.rate.Load()), a, c.size, pos+a >= c.size-1, limit
}

// room: enough is loaded that preview pictures may use the line too.
func (c *webCache) room() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.aheadLocked(c.pos)
	return a >= 12<<20 || c.pos+a >= c.size
}

// serveCached is the relay with loading ahead; false hands the request to the plain relay.
func serveCached(w http.ResponseWriter, r *http.Request, s *webStream) bool {
	c, err := openCache(r.Context(), s)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return true
	}
	if c == nil {
		return false
	}
	start, end := int64(0), c.size-1
	code := 200
	if rg, ok := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Range")), "bytes="); ok && !strings.Contains(rg, ",") {
		a, b, _ := strings.Cut(rg, "-")
		if a == "" {
			n, _ := strconv.ParseInt(b, 10, 64)
			start = max(c.size-n, 0)
		} else {
			start, _ = strconv.ParseInt(a, 10, 64)
			if n, err := strconv.ParseInt(b, 10, 64); err == nil {
				end = min(n, end)
			}
		}
		code = 206
		if start > end || start < 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", c.size))
			w.WriteHeader(416)
			return true
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, c.size))
	}
	ct := c.ctype
	if ct == "" || strings.HasPrefix(ct, "application/octet") || strings.HasPrefix(ct, "binary/") {
		ct = "video/mp4"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	w.WriteHeader(code)
	if r.Method == "HEAD" {
		return true
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	player := r.URL.Query().Get("peek") == ""
	buf := make([]byte, 128<<10)
	for off := start; off <= end; {
		// a short look at the end of the file (the index of an MP4) doesn't move the loading there
		n, err := c.read(r.Context(), buf[:min(int64(len(buf)), end-off+1)], off, player && (off < c.size-8<<20 || off-start > 9<<20 || start < c.size-8<<20))
		if err != nil {
			if r.Context().Err() == nil {
				panic(http.ErrAbortHandler) // cut the connection, so the player doesn't take it for the end
			}
			return true
		}
		if _, err := w.Write(buf[:n]); err != nil {
			return true
		}
		off += int64(n)
	}
	return true
}

// ---- Auto quality ----

// keepWarm keeps what was loaded while measuring for the player that opens the same file next.
func keepWarm(s *webStream) {
	wcMu.Lock()
	c := wcs[s]
	delete(wcs, s)
	if old := wcWarm[s.URL]; old != nil {
		go old.close()
	}
	wcWarm[s.URL] = c
	wcMu.Unlock()
	time.AfterFunc(25*time.Second, func() {
		wcMu.Lock()
		mine := wcWarm[s.URL] == c
		if mine {
			delete(wcWarm, s.URL)
		}
		wcMu.Unlock()
		if mine {
			c.close()
		}
	})
}

// heightNeed is about what a quality needs to play without waiting, in bytes/s.
func heightNeed(h int) float64 {
	mbit := 0.5
	switch {
	case h >= 2160:
		mbit = 18
	case h >= 1440:
		mbit = 9
	case h >= 1080:
		mbit = 5
	case h >= 720:
		mbit = 2.6
	case h >= 480:
		mbit = 1.3
	case h >= 360:
		mbit = 0.8
	}
	return mbit * 1e6 / 8
}

// pickAutoHeight chooses for Auto when a video has separate files instead of an adaptive stream:
// the best one the connection carries. The speed is measured on the best file the first time,
// which also gives it a head start if it is chosen.
func pickAutoHeight(s *webStream, qs []webQuality) int {
	best := 0
	for _, q := range qs {
		best = max(best, q.Height)
	}
	speed := float64(netSpeed.Load())
	if speed == 0 && best > 480 {
		b := s.pick(strconv.Itoa(best))
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		if c, err := openCache(ctx, b); err == nil && c != nil {
			t0, g0 := time.Now(), int64(0)
			for time.Since(t0) < 1600*time.Millisecond {
				time.Sleep(100 * time.Millisecond)
				if g := c.got.Load(); g0 == 0 && g > 0 {
					g0, t0 = g, time.Now()
				}
				if c.got.Load() >= 6<<20 {
					break
				}
			}
			if d := time.Since(t0).Seconds(); d > 0.05 {
				speed = float64(c.got.Load()-g0) / d
				netSpeed.Store(int64(speed))
			}
			if s.Dur > 0 && float64(c.size)/s.Dur*1.25 <= speed {
				keepWarm(b)
				cancel()
				return best
			}
			closeCache(b)
		}
		cancel()
	}
	if speed == 0 {
		return min(best, 720)
	}
	pick, low := 0, best
	for _, q := range qs {
		if q.Height <= 0 {
			continue
		}
		low = min(low, q.Height)
		if heightNeed(q.Height)*1.25 <= speed {
			pick = max(pick, q.Height)
		}
	}
	if pick == 0 {
		return low
	}
	return pick
}
