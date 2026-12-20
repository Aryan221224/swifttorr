//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Timeline peek: preview frames over the seek bar.
//
// How it stays useful at any connection speed (the approach of mpv's thumbfast and
// mpv_thumbnail_script, and VideoLAN's own media-library thumbnailer):
//   - A hidden libvlc player decodes just one frame (the keyframe at or before the time asked
//     for) straight into memory, scaled to peekW wide. Each grab opens the stream at that time
//     (:start-time) instead of seeking a running player, which is the reliable way in libvlc 3.
//   - Hovering shows the nearest frame already known at once, so there is always a picture, and
//     swaps in the exact one when it arrives. Grabs are never cancelled half-way (on a slow line
//     nothing would ever finish); when one is done the latest hover position is taken next.
//   - In the background a storyboard fills the timeline in passes of increasing density. Its
//     pieces are fetched below everything the player asks for (?peek=2), so it never takes
//     bandwidth from playback, and it stops when the stream cache holds video still to play.
//   - Frames are kept on disk per video, so a movie opened again has its peek straight away.
//   - HDR / Dolby Vision frames are tone-mapped, so they are not washed out.

const (
	peekW         = 480 // decoded frame width; shown at 256 logical px (sharp on 1x-1.8x screens)
	peekShowW     = 256
	hoverTimeout  = 75 * time.Second
	boardTimeout  = 4 * time.Minute
	boardMaxShots = 64
)

var (
	pVirtAlloc = k32.NewProc("VirtualAlloc")
	pStretchDI = gdi32.NewProc("StretchDIBits")
	pStretchMd = gdi32.NewProc("SetStretchBltMode")
	pBrushOrg  = gdi32.NewProc("SetBrushOrgEx")
	pRgnRound  = gdi32.NewProc("CreateRoundRectRgn")
	pSetRgn    = user32.NewProc("SetWindowRgn")
)

// ---- vmem frame capture ----

// grabSlot is the capture state of one hidden player. Its pixel buffers live outside the Go heap
// (VirtualAlloc) because libvlc writes into them from its own threads.
type grabSlot struct {
	mu        sync.Mutex
	buf, junk uintptr // the captured frame; where later frames go once one is captured
	cap       int
	w, h      int
	got       atomic.Bool
	frame     chan struct{}
}

var (
	grabSlots   [3]*grabSlot // index = libvlc opaque value (1 hover, 2 storyboard)
	vmemOnce    sync.Once
	cbFormat    uintptr
	cbCleanup   uintptr
	cbLock      uintptr
	cbUnlock    uintptr
	cbDisplay   uintptr
	vmemProcErr error
)

func slotOf(id uintptr) *grabSlot {
	if id > 0 && id < uintptr(len(grabSlots)) {
		return grabSlots[id]
	}
	return nil
}

func vmemFormat(opaque, chroma, width, height, pitches, lines uintptr) uintptr {
	s := slotOf(*(*uintptr)(ptrOf(opaque)))
	if s == nil {
		return 0
	}
	sw, sh := *(*uint32)(ptrOf(width)), *(*uint32)(ptrOf(height))
	if sw == 0 || sh == 0 {
		return 0
	}
	w := peekW
	h := int(math.Round(float64(peekW)*float64(sh)/float64(sw)/2)) * 2
	if h > peekW { // portrait video: bound the height instead
		h = peekW
		w = int(math.Round(float64(peekW)*float64(sw)/float64(sh)/2)) * 2
	}
	h = max(h, 2)
	need := w * h * 4
	s.mu.Lock()
	if need > s.cap {
		a, _, _ := pVirtAlloc.Call(0, uintptr(need), 0x3000, 0x04) // MEM_COMMIT|MEM_RESERVE, RW
		b, _, _ := pVirtAlloc.Call(0, uintptr(need), 0x3000, 0x04)
		if a == 0 || b == 0 {
			s.mu.Unlock()
			return 0 // (rare) out of memory: the grab times out, the next one retries
		}
		s.buf, s.junk, s.cap = a, b, need // old blocks are leaked on purpose: VLC may still hold them
	}
	s.w, s.h = w, h
	s.mu.Unlock()
	copy((*[4]byte)(ptrOf(chroma))[:], "RV32")
	*(*uint32)(ptrOf(width)), *(*uint32)(ptrOf(height)) = uint32(w), uint32(h)
	*(*uint32)(ptrOf(pitches)), *(*uint32)(ptrOf(lines)) = uint32(w*4), uint32(h)
	return 1
}

func vmemCleanup(opaque uintptr) uintptr { return 0 }

func vmemLock(opaque, planes uintptr) uintptr {
	s := slotOf(opaque)
	if s == nil {
		return 0
	}
	s.mu.Lock()
	b := s.buf
	if s.got.Load() {
		b = s.junk // keep the captured frame intact while it is copied out
	}
	s.mu.Unlock()
	*(*uintptr)(ptrOf(planes)) = b
	return 0
}

func vmemUnlock(opaque, picture, planes uintptr) uintptr { return 0 }

func vmemDisplay(opaque, picture uintptr) uintptr {
	if s := slotOf(opaque); s != nil && s.got.CompareAndSwap(false, true) {
		select {
		case s.frame <- struct{}{}:
		default:
		}
	}
	return 0
}

// thumb is one preview frame: BGRA pixels, top-down.
type thumb struct {
	w, h int
	pix  []byte
}

// grabFrame decodes the frame of url at ms into a thumb, using slot id (1 or 2).
func grabFrame(ctx context.Context, l *libvlc, id int, url string, extra []string, ms int64, timeout time.Duration) (*thumb, error) {
	vmemOnce.Do(func() {
		for _, n := range []string{"libvlc_video_set_callbacks", "libvlc_video_set_format_callbacks", "libvlc_media_player_release"} {
			if _, ok := l.procs[n]; !ok {
				vmemProcErr = errors.New("libvlc lacks " + n)
			}
		}
		cbFormat = syscall.NewCallback(vmemFormat)
		cbCleanup = syscall.NewCallback(vmemCleanup)
		cbLock = syscall.NewCallback(vmemLock)
		cbUnlock = syscall.NewCallback(vmemUnlock)
		cbDisplay = syscall.NewCallback(vmemDisplay)
		for i := 1; i < len(grabSlots); i++ {
			grabSlots[i] = &grabSlot{frame: make(chan struct{}, 1)}
		}
	})
	if vmemProcErr != nil {
		return nil, vmemProcErr
	}
	s := grabSlots[id]
	s.got.Store(false)
	select { // drop a stale signal
	case <-s.frame:
	default:
	}
	u, err := syscall.BytePtrFromString(url)
	if err != nil {
		return nil, err
	}
	m := l.call("libvlc_media_new_location", l.inst, uintptr(unsafe.Pointer(u)))
	if m == 0 {
		return nil, errors.New("can't open the stream")
	}
	// keyframe only (fast seek), no audio or subtitles, software decode (a single frame: a GPU
	// surface would only have to be copied back), small network cache
	l.addTrusted(m, extra)
	for _, o := range []string{":no-audio", ":no-spu", ":no-sub-autodetect-file", ":input-fast-seek",
		":avcodec-hw=none", ":avcodec-threads=0", ":network-caching=800", ":http-reconnect",
		fmt.Sprintf(":start-time=%.3f", float64(ms)/1000)} {
		b, _ := syscall.BytePtrFromString(o)
		l.call("libvlc_media_add_option", m, uintptr(unsafe.Pointer(b)))
	}
	mp := l.call("libvlc_media_player_new_from_media", m)
	l.call("libvlc_media_release", m)
	if mp == 0 {
		return nil, errors.New("can't create the frame grabber")
	}
	defer func() {
		l.call("libvlc_media_player_stop", mp) // blocks until VLC's threads are done
		l.call("libvlc_media_player_release", mp)
	}()
	l.call("libvlc_video_set_callbacks", mp, cbLock, cbUnlock, cbDisplay, uintptr(id))
	l.call("libvlc_video_set_format_callbacks", mp, cbFormat, cbCleanup)
	l.call("libvlc_media_player_play", mp)
	tm := time.NewTimer(timeout)
	defer tm.Stop()
	select {
	case <-s.frame:
	case <-tm.C:
		return nil, errors.New("timed out")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.mu.Lock()
	w, h, b := s.w, s.h, s.buf
	s.mu.Unlock()
	if w <= 0 || h <= 0 || b == 0 {
		return nil, errors.New("no picture")
	}
	pix := make([]byte, w*h*4)
	copy(pix, unsafe.Slice((*byte)(ptrOf(b)), w*h*4))
	return &thumb{w: w, h: h, pix: pix}, nil
}

// ---- HDR tone mapping (PQ / BT.2020 -> SDR / BT.709) ----

var hdrTitleRe = regexp.MustCompile(`(?i)\b(hdr|hdr10\+?|dv|dovi|dolby[ ._-]?vision)\b`)

var pqLUT = func() (t [256]float64) {
	const m1, m2, c1, c2, c3 = 0.1593017578125, 78.84375, 0.8359375, 18.8515625, 18.6875
	for i := range t {
		e := math.Pow(float64(i)/255, 1/m2)
		l := math.Pow(max(e-c1, 0)/(c2-c3*e), 1/m1) * 10000 // nits
		t[i] = l / 203                                      // 1.0 = SDR reference white
	}
	return
}()

func srgbEncode(v float64) byte {
	v = min(max(v, 0), 1)
	if v <= 0.0031308 {
		v *= 12.92
	} else {
		v = 1.055*math.Pow(v, 1/2.4) - 0.055
	}
	return byte(v*255 + 0.5)
}

// toneMap converts a frame decoded from PQ-encoded BT.2020 video to SDR in place.
func toneMap(t *thumb) {
	const white = 1000.0 / 203 // highlights up to ~1000 nits roll off smoothly
	tm := func(x float64) float64 { return x * (1 + x/(white*white)) / (1 + x) }
	for i := 0; i+3 < len(t.pix); i += 4 {
		b, g, r := pqLUT[t.pix[i]], pqLUT[t.pix[i+1]], pqLUT[t.pix[i+2]]
		r2 := 1.6605*r - 0.5876*g - 0.0728*b
		g2 := -0.1246*r + 1.1329*g - 0.0083*b
		b2 := -0.0182*r - 0.1006*g + 1.1187*b
		t.pix[i], t.pix[i+1], t.pix[i+2] = srgbEncode(tm(max(b2, 0))), srgbEncode(tm(max(g2, 0))), srgbEncode(tm(max(r2, 0)))
	}
}

// ---- the peek engine of one open video ----

type peeker struct {
	l      *libvlc
	url    string   // the player's stream URL
	opts   []string // libvlc options it needs (a web video's headers)
	web    bool     // a web video (straight from the site), not a torrent stream
	dir    string   // disk cache for this video ("" = memory only)
	hdr    bool
	notify func() // something new to show (called on a worker goroutine)

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	frames  map[int64]*thumb // by time (ms)
	times   []int64          // sorted keys of frames
	pending int64            // the hover grab in progress (-1 none)

	length    atomic.Int64 // video length (ms), once known
	want      atomic.Int64 // latest hover target (ms), -1 none
	wake      chan struct{}
	lastHover atomic.Int64 // unix ms of the last hover request
}

var reStreamKey = regexp.MustCompile(`/stream/([0-9a-fA-F]{40})/([^/?]+)`)

func newPeeker(l *libvlc, url, title string, opts []string, notify func()) *peeker {
	ctx, cancel := context.WithCancel(context.Background())
	pk := &peeker{l: l, url: url, opts: opts, web: !strings.HasPrefix(url, "http://127.0.0.1:"), hdr: hdrTitleRe.MatchString(title), notify: notify, ctx: ctx, cancel: cancel,
		frames: map[int64]*thumb{}, pending: -1, wake: make(chan struct{}, 1)}
	pk.want.Store(-1)
	if m := reStreamKey.FindStringSubmatch(url); m != nil && peekCacheDir != "" {
		pk.dir = filepath.Join(peekCacheDir, strings.ToLower(m[1])+"-"+m[2])
	}
	go pk.loadDisk()
	go pk.hoverLoop()
	go pk.boardLoop()
	return pk
}

func (pk *peeker) stop() { pk.cancel() }

func (pk *peeker) peekURL(mode int) string {
	if pk.web {
		return pk.url // straight from the site
	}
	sep := "?"
	if strings.Contains(pk.url, "?") {
		sep = "&"
	}
	return pk.url + sep + "peek=" + strconv.Itoa(mode)
}

// step is the time resolution of hover frames: 2 s, or finer-grained for very long videos.
func (pk *peeker) step() int64 {
	return max(2000, pk.length.Load()/1500)
}

func (pk *peeker) put(ms int64, t *thumb, save bool) {
	pk.mu.Lock()
	if _, ok := pk.frames[ms]; !ok {
		i := sort.Search(len(pk.times), func(i int) bool { return pk.times[i] >= ms })
		pk.times = append(pk.times, 0)
		copy(pk.times[i+1:], pk.times[i:])
		pk.times[i] = ms
	}
	pk.frames[ms] = t
	pk.mu.Unlock()
	if save && pk.dir != "" {
		go pk.saveDisk(ms, t)
	}
}

// nearest returns the known frame closest to ms, and its time.
func (pk *peeker) nearest(ms int64) (*thumb, int64) {
	pk.mu.Lock()
	defer pk.mu.Unlock()
	if len(pk.times) == 0 {
		return nil, -1
	}
	i := sort.Search(len(pk.times), func(i int) bool { return pk.times[i] >= ms })
	best := -1
	for _, j := range []int{i - 1, i} {
		if j >= 0 && j < len(pk.times) && (best < 0 || abs64(pk.times[j]-ms) < abs64(pk.times[best]-ms)) {
			best = j
		}
	}
	return pk.frames[pk.times[best]], pk.times[best]
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// has reports whether a frame within tol of ms is known.
func (pk *peeker) has(ms, tol int64) bool {
	_, at := pk.nearest(ms)
	return at >= 0 && abs64(at-ms) <= tol
}

// request asks for the frame at ms (the viewer is pointing there).
func (pk *peeker) request(ms int64) {
	pk.want.Store(ms)
	pk.lastHover.Store(time.Now().UnixMilli())
	select {
	case pk.wake <- struct{}{}:
	default:
	}
}

// loading reports whether a frame for around ms is being fetched for the viewer right now.
func (pk *peeker) loading(ms int64) bool {
	pk.mu.Lock()
	defer pk.mu.Unlock()
	return pk.pending >= 0 && abs64(pk.pending-ms) <= max(2000, pk.length.Load()/1500)
}

func (pk *peeker) grab(id int, ms int64, timeout time.Duration) bool {
	mode := 1
	if id == 2 {
		mode = 2
	}
	t0 := time.Now()
	t, err := grabFrame(pk.ctx, pk.l, id, pk.peekURL(mode), pk.opts, ms, timeout)
	if pk.ctx.Err() != nil {
		return false
	}
	if err != nil {
		log.Printf("peek: frame at %s (mode %d) failed after %s: %v", fmtTime(ms), mode, time.Since(t0).Round(time.Millisecond), err)
		return false
	}
	log.Printf("peek: frame at %s (mode %d) in %s", fmtTime(ms), mode, time.Since(t0).Round(time.Millisecond))
	if pk.hdr {
		toneMap(t)
	}
	pk.put(ms, t, true)
	pk.notify()
	return true
}

func (pk *peeker) hoverLoop() {
	for {
		select {
		case <-pk.ctx.Done():
			return
		case <-pk.wake:
		}
		ms := pk.want.Load()
		if ms < 0 {
			continue
		}
		st := pk.step()
		b := (ms + st/2) / st * st
		if pk.has(b, st/2) {
			continue
		}
		pk.mu.Lock()
		pk.pending = b
		pk.mu.Unlock()
		pk.grab(1, b, hoverTimeout)
		pk.mu.Lock()
		pk.pending = -1
		pk.mu.Unlock()
		pk.notify()
		// the viewer may have moved on meanwhile: look at the latest position next
		select {
		case pk.wake <- struct{}{}:
		default:
		}
	}
}

// boardLoop fills the timeline in passes of increasing density (8, 16, 32, 64 frames), never
// while a hover frame is being fetched or was asked for in the last few seconds.
func (pk *peeker) boardLoop() {
	sleep := func(d time.Duration) bool {
		select {
		case <-pk.ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	if !sleep(8 * time.Second) { // let playback start first
		return
	}
	most := boardMaxShots
	if pk.web {
		most = 32 // each frame is fetched from the site: a lighter storyboard
	}
	for n := 8; n <= most; n *= 2 {
		for i := 0; i < n; i++ {
			for {
				l := pk.length.Load()
				busy := pk.loading(pk.want.Load()) || time.Now().UnixMilli()-pk.lastHover.Load() < 4000
				if l > 0 && !busy {
					break
				}
				if !sleep(time.Second) {
					return
				}
			}
			l := pk.length.Load()
			ms := int64((float64(i) + 0.5) / float64(n) * float64(l))
			if pk.has(ms, l/int64(2*n)) {
				continue
			}
			if !pk.grab(2, ms, boardTimeout) {
				// cache full of unplayed video, or the swarm is too slow right now: try later
				if !sleep(20 * time.Second) {
					return
				}
			}
		}
	}
}

// ---- disk cache ----

func (pk *peeker) saveDisk(ms int64, t *thumb) {
	if privateMode.Load() {
		return // private: preview frames stay in memory only
	}
	if err := os.MkdirAll(pk.dir, 0o755); err != nil {
		return
	}
	img := image.NewRGBA(image.Rect(0, 0, t.w, t.h))
	for i := 0; i+3 < len(t.pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = t.pix[i+2], t.pix[i+1], t.pix[i], 255
	}
	var b bytes.Buffer
	if jpeg.Encode(&b, img, &jpeg.Options{Quality: 88}) != nil {
		return
	}
	tmp := filepath.Join(pk.dir, strconv.FormatInt(ms, 10)+".tmp")
	if os.WriteFile(tmp, b.Bytes(), 0o644) == nil {
		_ = os.Rename(tmp, filepath.Join(pk.dir, strconv.FormatInt(ms, 10)+".jpg"))
	}
}

func (pk *peeker) loadDisk() {
	if pk.dir == "" {
		return
	}
	ents, err := os.ReadDir(pk.dir)
	if err != nil {
		return
	}
	n := 0
	for _, e := range ents {
		name := e.Name()
		if !strings.HasSuffix(name, ".jpg") || pk.ctx.Err() != nil {
			continue
		}
		ms, err := strconv.ParseInt(strings.TrimSuffix(name, ".jpg"), 10, 64)
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(pk.dir, name))
		if err != nil {
			continue
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			continue
		}
		r := img.Bounds()
		t := &thumb{w: r.Dx(), h: r.Dy(), pix: make([]byte, r.Dx()*r.Dy()*4)}
		i := 0
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				cr, cg, cb, _ := img.At(x, y).RGBA()
				t.pix[i], t.pix[i+1], t.pix[i+2], t.pix[i+3] = byte(cb>>8), byte(cg>>8), byte(cr>>8), 255
				i += 4
			}
		}
		pk.put(ms, t, false)
		n++
	}
	if n > 0 {
		pk.notify()
	}
}

// ---- the popup over the seek bar ----

type bitmapInfo struct {
	size                         uint32
	width, height                int32
	planes, bitCount             uint16
	compression, sizeImage       uint32
	xPels, yPels, clrUsed, clrIm uint32
}

var peekClassOnce sync.Once
var peekProcCB = syscall.NewCallback(peekProc)

const wmPeekReady = wmApp + 7

// peekShow shows the popup for bar-local x (on the seek track) of the window hosting the bar.
func (p *uiPlayer) peekShow(x int32) {
	if p.vp == nil || p.pk == nil {
		return
	}
	l := p.vp.lengthMs()
	if l <= 0 {
		return
	}
	p.pk.length.Store(l)
	p.peekMs = int64(p.seekFrac(x) * float64(l))
	p.peekX = x
	p.pk.request(p.peekMs)
	if p.peekWnd == 0 {
		inst, _, _ := pGetModule.Call(0)
		peekClassOnce.Do(func() {
			c := wndClassEx{proc: peekProcCB, inst: inst, class: utf16p("SwiftTorrPeek")}
			c.size = uint32(unsafe.Sizeof(c))
			pRegCls.Call(uintptr(unsafe.Pointer(&c)))
		})
		p.peekWnd, _, _ = pCreateW.Call(wsExTool|wsExNoAct|0x8 /*TOPMOST*/, uintptr(unsafe.Pointer(utf16p("SwiftTorrPeek"))), 0,
			wsPopup, 0, 0, 10, 10, p.hwnd, 0, inst, 0)
	}
	p.peekPlace()
}

// peekPlace sizes and positions the popup above the cursor, inside the player window.
func (p *uiPlayer) peekPlace() {
	if p.peekWnd == 0 {
		return
	}
	s := p.px
	w := s(peekShowW)
	imgH := w * 9 / 16
	if t, _ := p.pk.nearest(p.peekMs); t != nil {
		imgH = int32(float64(w) * float64(t.h) / float64(t.w))
	}
	pad := s(4)
	labelH := s(26)
	ww, wh := w+2*pad, imgH+2*pad+labelH
	host, top := p.barHost()
	a := p.areasFor(p.barWidth())[hSeek]
	pt := point{p.peekX, top + a.t}
	pClient2.Call(host, uintptr(unsafe.Pointer(&pt)))
	var wr rect
	pGetRect.Call(p.hwnd, uintptr(unsafe.Pointer(&wr)))
	if p.fullscreen {
		wr = p.monitorRect()
	}
	x := min(max(pt.x-ww/2, wr.l+s(6)), wr.r-ww-s(6))
	y := pt.y - wh - s(12)
	if ww != p.peekSize.x || wh != p.peekSize.y {
		p.peekSize = point{ww, wh}
		rgn, _, _ := pRgnRound.Call(0, 0, uintptr(ww+1), uintptr(wh+1), uintptr(s(14)), uintptr(s(14)))
		pSetRgn.Call(p.peekWnd, rgn, 1)
	}
	pSetPos.Call(p.peekWnd, ^uintptr(0) /*HWND_TOPMOST*/, uintptr(x), uintptr(y), uintptr(ww), uintptr(wh), swpNoAct|0x40 /*SHOWWINDOW*/)
	pInval.Call(p.peekWnd, 0, 0)
}

func (p *uiPlayer) peekHide() {
	if p.peekWnd != 0 {
		pShowWin.Call(p.peekWnd, swHide)
	}
	if p.pk != nil {
		p.pk.want.Store(-1)
	}
}

func (p *uiPlayer) peekVisible() bool {
	if p.peekWnd == 0 {
		return false
	}
	v, _, _ := pIsVis.Call(p.peekWnd)
	return v != 0
}

func (p *uiPlayer) paintPeek(hdc uintptr) {
	s := p.px
	w, h := p.peekSize.x, p.peekSize.y
	if w <= 0 || h <= 0 {
		return
	}
	mdc, _, _ := pCreateDC.Call(hdc)
	bmp, _, _ := pCreateBmp.Call(hdc, uintptr(w), uintptr(h))
	old, _, _ := pSelObj.Call(mdc, bmp)
	pSetBk.Call(mdc, 1)
	defer func() {
		pBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), mdc, 0, 0, srcCopy)
		pSelObj.Call(mdc, old)
		pDelObj.Call(bmp)
		pDelDC.Call(mdc)
	}()
	p.fill(mdc, rect{0, 0, w, h}, rgb(28, 28, 32))
	pad, labelH := s(4), s(26)
	img := rect{pad, pad, w - pad, h - pad - labelH}
	t, at := p.pk.nearest(p.peekMs)
	exact := t != nil && abs64(at-p.peekMs) <= max(2000, p.pk.step())
	if t != nil {
		bi := bitmapInfo{width: int32(t.w), height: -int32(t.h), planes: 1, bitCount: 32}
		bi.size = uint32(unsafe.Sizeof(bi))
		pStretchMd.Call(mdc, 4) // HALFTONE: smooth downscaling
		pBrushOrg.Call(mdc, 0, 0, 0)
		pStretchDI.Call(mdc, uintptr(img.l), uintptr(img.t), uintptr(img.r-img.l), uintptr(img.b-img.t),
			0, 0, uintptr(t.w), uintptr(t.h), uintptr(unsafe.Pointer(&t.pix[0])), uintptr(unsafe.Pointer(&bi)), 0, srcCopy)
	} else {
		p.fill(mdc, img, rgb(44, 44, 50))
	}
	label := fmtTime(p.peekMs)
	col := colText
	if !exact {
		if p.pk.loading(p.peekMs) || t == nil {
			label += "  ·  loading"
		} else {
			label += "  ·  ≈ " + fmtTime(at)
		}
		col = colDim
	}
	p.text(mdc, label, rect{0, h - pad - labelH, w, h - pad}, dtCenter, col, p.small)
}

func peekProc(hwnd, msg, wp, lp uintptr) uintptr {
	p := theP
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBegin.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if p != nil && p.peekWnd == hwnd && p.pk != nil {
			p.paintPeek(hdc)
		}
		pEnd.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case 0x0084: // WM_NCHITTEST: let the mouse fall through
		return ^uintptr(0) // HTTRANSPARENT
	}
	r, _, _ := pDefProc.Call(hwnd, msg, wp, lp)
	return r
}
