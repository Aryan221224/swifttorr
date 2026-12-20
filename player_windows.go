//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// The embedded player: a native window with a video surface drawn by libvlc and SwiftTorr's own
// controls (play/pause, seek with a buffered-ahead bar, volume, audio and subtitle tracks,
// fullscreen with an auto-hiding floating bar), all on one UI thread. "Smart buffering" pauses once,
// for just long enough, when the connection is slower than the video so it then plays to the end
// without stalling.

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	k32      = syscall.NewLazyDLL("kernel32.dll")
	pCreateW = user32.NewProc("CreateWindowExW")
	pRegCls  = user32.NewProc("RegisterClassExW")
	pDefProc = user32.NewProc("DefWindowProcW")
	pGetMsg  = user32.NewProc("GetMessageW")
	pTransl  = user32.NewProc("TranslateMessage")
	pDisp    = user32.NewProc("DispatchMessageW")
	pPostQ   = user32.NewProc("PostQuitMessage")
	pPostMsg = user32.NewProc("PostMessageW")
	pShowWin = user32.NewProc("ShowWindow")
	pDestroy = user32.NewProc("DestroyWindow")
	pMove    = user32.NewProc("MoveWindow")
	pSetPos  = user32.NewProc("SetWindowPos")
	pGetCli  = user32.NewProc("GetClientRect")
	pGetRect = user32.NewProc("GetWindowRect")
	pInval   = user32.NewProc("InvalidateRect")
	pBegin   = user32.NewProc("BeginPaint")
	pEnd     = user32.NewProc("EndPaint")
	pFillR   = user32.NewProc("FillRect")
	pDrawT   = user32.NewProc("DrawTextW")
	pSetTmr  = user32.NewProc("SetTimer")
	pKillTmr = user32.NewProc("KillTimer")
	pSetCap  = user32.NewProc("SetCapture")
	pRelCap  = user32.NewProc("ReleaseCapture")
	pLoadCur = user32.NewProc("LoadCursorW")
	pSetCur  = user32.NewProc("SetCursor")
	pSetFoc  = user32.NewProc("SetFocus")
	pSetText = user32.NewProc("SetWindowTextW")
	pGetStyl = user32.NewProc("GetWindowLongPtrW")
	pSetStyl = user32.NewProc("SetWindowLongPtrW")
	pMonFrom = user32.NewProc("MonitorFromWindow")
	pMonInfo = user32.NewProc("GetMonitorInfoW")
	pPopup   = user32.NewProc("CreatePopupMenu")
	pAppend  = user32.NewProc("AppendMenuW")
	pTrack   = user32.NewProc("TrackPopupMenu")
	pDestMn  = user32.NewProc("DestroyMenu")
	pClient2 = user32.NewProc("ClientToScreen")
	pGetKey  = user32.NewProc("GetKeyState")
	pDpiWin  = user32.NewProc("GetDpiForWindow")
	pDpiCtx  = user32.NewProc("SetThreadDpiAwarenessContext")
	pIconRes = user32.NewProc("CreateIconFromResourceEx")
	pForeWnd = user32.NewProc("SetForegroundWindow")
	pIsIcon  = user32.NewProc("IsIconic")
	pIsVis   = user32.NewProc("IsWindowVisible")
	pLayered = user32.NewProc("SetLayeredWindowAttributes")
	pCurPos  = user32.NewProc("GetCursorPos")
	pSysPar  = user32.NewProc("SystemParametersInfoW")

	pCreateDC   = gdi32.NewProc("CreateCompatibleDC")
	pCreateBmp  = gdi32.NewProc("CreateCompatibleBitmap")
	pSelObj     = gdi32.NewProc("SelectObject")
	pDelObj     = gdi32.NewProc("DeleteObject")
	pDelDC      = gdi32.NewProc("DeleteDC")
	pBitBlt     = gdi32.NewProc("BitBlt")
	pSolidBrush = gdi32.NewProc("CreateSolidBrush")
	pSetBk      = gdi32.NewProc("SetBkMode")
	pSetTxtCol  = gdi32.NewProc("SetTextColor")
	pCreateFont = gdi32.NewProc("CreateFontW")
	pPolygon    = gdi32.NewProc("Polygon")
	pRoundRect  = gdi32.NewProc("RoundRect")
	pEllipse    = gdi32.NewProc("Ellipse")
	pStockObj   = gdi32.NewProc("GetStockObject")

	pGetModule = k32.NewProc("GetModuleHandleW")
	pLoadLib   = k32.NewProc("LoadLibraryW")
	pGetProc   = k32.NewProc("GetProcAddress")
	pDwmAttr   = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
)

var darkOnce sync.Once

// useDarkTheme gives the player a dark title bar and dark popup menus, like the rest of the UI.
// The menu part uses uxtheme's SetPreferredAppMode (ordinal 135), present on Windows 10 1903+.
func useDarkTheme(hwnd uintptr) {
	darkOnce.Do(func() {
		if m, _, _ := pLoadLib.Call(uintptr(unsafe.Pointer(utf16p("uxtheme.dll")))); m != 0 {
			if f, _, _ := pGetProc.Call(m, 135); f != 0 {
				syscall.SyscallN(f, 2) // ForceDark
			}
			if f, _, _ := pGetProc.Call(m, 136); f != 0 {
				syscall.SyscallN(f) // FlushMenuThemes
			}
		}
	})
	if pDwmAttr.Find() == nil {
		on := int32(1)
		pDwmAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&on)), 4) // DWMWA_USE_IMMERSIVE_DARK_MODE
	}
}

const (
	wmDestroy    = 0x0002
	wmSize       = 0x0005
	wmClose      = 0x0010
	wmPaint      = 0x000F
	wmEraseBkgnd = 0x0014
	wmSetCursor  = 0x0020
	wmGetMinMax  = 0x0024
	wmKeyDown    = 0x0100
	wmSysKeyDown = 0x0104
	wmTimer      = 0x0113
	wmMouseMove  = 0x0200
	wmLButtonDn  = 0x0201
	wmLButtonUp  = 0x0202
	wmLDblClk    = 0x0203
	wmMouseWheel = 0x020A
	wmDpiChanged = 0x02E0
	wmApp        = 0x8000
	wmOpenMedia  = wmApp + 1
	wmReleased   = wmApp + 2

	wsOverlapped = 0x00CF0000
	wsPopup      = 0x80000000
	wsVisible    = 0x10000000
	wsChild      = 0x40000000
	wsClipKids   = 0x02000000
	wsClipSibl   = 0x04000000
	wsExLayered  = 0x00080000
	wsExTool     = 0x00000080
	wsExNoAct    = 0x08000000

	swHide, swShowNA, swShow, swRestore = 0, 4, 5, 9
	swpFrame, swpNoZ, swpNoAct          = 0x0020, 0x0004, 0x0010
	csDblClks                           = 0x0008
	tpmReturn, tpmBottom                = 0x0100, 0x0020
	mfString, mfChecked, mfGrayed       = 0x0000, 0x0008, 0x0001
	dtCenter, dtVCenter, dtSingle       = 0x1, 0x4, 0x20
	dtLeft, dtRight                     = 0x0, 0x2
	dtNoPrefix, dtEllipsis              = 0x800, 0x8000
	srcCopy                             = 0x00CC0020
	nullPen                             = 8
	vkSpace, vkEsc, vkLeft, vkUp        = 0x20, 0x1B, 0x25, 0x26
	vkRight, vkDown, vkF11              = 0x27, 0x28, 0x7A
	vkShift, vkControl                  = 0x10, 0x11
	timerUI                             = 1
	spiGetWorkArea                      = 0x0030
	lwaAlpha                            = 2
	monDefaultNearest                   = 2

	stateOpening, stateBuffering, statePlay = 1, 2, 3
	statePaused, stateStopped, stateEnded   = 4, 5, 6
	stateError                              = 7
)

type rect struct{ l, t, r, b int32 }
type point struct{ x, y int32 }
type msgT struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}
type wndClassEx struct {
	size     uint32
	style    uint32
	proc     uintptr
	clsExtra int32
	wndExtra int32
	inst     uintptr
	icon     uintptr
	cursor   uintptr
	bg       uintptr
	menu     *uint16
	class    *uint16
	iconSm   uintptr
}
type paintStruct struct {
	hdc      uintptr
	erase    int32
	rc       rect
	restore  int32
	incUpd   int32
	reserved [32]byte
}
type monitorInfo struct {
	size    uint32
	monitor rect
	work    rect
	flags   uint32
}

func rgb(r, g, b int) uintptr { return uintptr(r | g<<8 | b<<16) }

var (
	colBar    = rgb(24, 24, 27)
	colLine   = rgb(48, 48, 54)
	colText   = rgb(240, 240, 245)
	colDim    = rgb(152, 152, 160)
	colTrack  = rgb(66, 66, 72)
	colBuf    = rgb(118, 118, 128)
	colAccent = rgb(10, 132, 255)
	colHover  = rgb(54, 54, 60)
	colBad    = rgb(255, 69, 58)
)

// ---- the player's state, owned by the UI thread ----

type uiPlayer struct {
	hwnd, video, overlay uintptr
	lib                  *libvlc
	vp                   *vlcPlayer
	evs                  *vlcEvents
	health               streamHealth
	onPos                func(posMs, lenMs int64)
	pendingSeek          int64 // resume position, applied once the stream is playing
	lastPos              time.Time
	title                string
	quals                []string // a web video's qualities (Quality menu); empty otherwise
	qualCur              int
	switchQual           func(i int) (playJob, error)
	scale                float64
	font, small          uintptr
	brushes              map[uintptr]uintptr

	fullscreen bool
	savedStyle uintptr
	savedRect  rect
	drag       int // 0 none, 1 seek, 2 volume
	dragFrac   float64
	hover      int
	muted      bool
	closing    bool

	overlayUntil time.Time // fullscreen bar stays visible until then
	cursorHidden bool
	lastCur      point

	// smart buffering
	started    time.Time
	lastHealth time.Time
	rateEMA    float64
	aheadSec   float64
	smartWait  bool
	userPaused bool      // the viewer paused: never resume on our own
	smartDone  time.Time // last time a smart wait ended (no new one right after)
	smartOff   time.Time // the user chose to play anyway: don't intervene until then
	waitETA    float64
	bitrate    float64 // the video's average bytes/s, measured from its size and length

	buffering atomic.Int32 // percent*10, or -1 when not buffering
	evState   atomic.Int32 // last libvlc event type (error / ended)
	icon      uintptr

	// timeline peek (thumb_windows.go)
	pk       *peeker
	peekWnd  uintptr
	peekMs   int64
	peekX    int32
	peekSize point
}

var (
	plMu      sync.Mutex
	plRunning bool
	plHwnd    uintptr
	plJobs    = make(chan playJob, 1)
	plDone    chan struct{}
	theP      *uiPlayer
	lastVol   = 100 // remembered between videos
	wndProcCB = syscall.NewCallback(wndProc)
	vidProcCB = syscall.NewCallback(vidProc)
	barProcCB = syscall.NewCallback(barProc)
)

// playEmbedded opens (or replaces what is playing in) SwiftTorr's own player window.
func playEmbedded(job playJob) error {
	lib, err := getLibVLC()
	if err != nil {
		return err
	}
	plMu.Lock()
	for plRunning && theP != nil && theP.closing { // an old window is still shutting down
		d := plDone
		plMu.Unlock()
		<-d
		plMu.Lock()
	}
	if plRunning {
		select {
		case <-plJobs:
		default:
		}
		plJobs <- job
		h := plHwnd
		plMu.Unlock()
		pPostMsg.Call(h, wmOpenMedia, 0, 0)
		return nil
	}
	plRunning = true
	plDone = make(chan struct{})
	ready := make(chan error, 1)
	go runPlayer(lib, job, ready)
	plMu.Unlock()
	return <-ready
}

func runPlayer(lib *libvlc, job playJob, ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := &uiPlayer{lib: lib, scale: 1, hover: -1, brushes: map[uintptr]uintptr{}}
	p.buffering.Store(-1)
	defer func() {
		plMu.Lock()
		plRunning = false
		theP = nil
		close(plDone)
		plMu.Unlock()
		p.freeGDI()
	}()
	if pDpiCtx.Find() == nil {
		pDpiCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
	}
	plMu.Lock()
	theP = p
	plMu.Unlock()
	if err := p.create(); err != nil {
		ready <- err
		return
	}
	plMu.Lock()
	plHwnd = p.hwnd
	plMu.Unlock()
	if err := p.open(job); err != nil {
		if p.overlay != 0 {
			pDestroy.Call(p.overlay)
		}
		pDestroy.Call(p.hwnd)
		ready <- err
		return
	}
	ready <- nil
	var m msgT
	for {
		r, _, _ := pGetMsg.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTransl.Call(uintptr(unsafe.Pointer(&m)))
		pDisp.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func utf16p(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }

var classesOnce sync.Once

func (p *uiPlayer) create() error {
	inst, _, _ := pGetModule.Call(0)
	cur, _, _ := pLoadCur.Call(0, 32512)
	black, _, _ := pStockObj.Call(4) // BLACK_BRUSH
	p.icon = loadAppIcon()
	classesOnce.Do(func() {
		wc := wndClassEx{style: csDblClks, proc: wndProcCB, inst: inst, icon: p.icon, cursor: cur, class: utf16p("SwiftTorrPlayer"), iconSm: p.icon}
		wc.size = uint32(unsafe.Sizeof(wc))
		pRegCls.Call(uintptr(unsafe.Pointer(&wc)))
		vc := wndClassEx{style: csDblClks, proc: vidProcCB, inst: inst, cursor: cur, bg: black, class: utf16p("SwiftTorrVideo")}
		vc.size = uint32(unsafe.Sizeof(vc))
		pRegCls.Call(uintptr(unsafe.Pointer(&vc)))
		bc := wndClassEx{style: csDblClks, proc: barProcCB, inst: inst, cursor: cur, class: utf16p("SwiftTorrBar")}
		bc.size = uint32(unsafe.Sizeof(bc))
		pRegCls.Call(uintptr(unsafe.Pointer(&bc)))
	})
	hw, _, err := pCreateW.Call(0, uintptr(unsafe.Pointer(utf16p("SwiftTorrPlayer"))), uintptr(unsafe.Pointer(utf16p("SwiftTorr Player"))),
		wsOverlapped|wsClipKids|wsClipSibl, 0, 0, 960, 600, 0, 0, inst, 0)
	if hw == 0 {
		return fmt.Errorf("can't create the player window: %v", err)
	}
	p.hwnd = hw
	useDarkTheme(hw)
	vw, _, _ := pCreateW.Call(0, uintptr(unsafe.Pointer(utf16p("SwiftTorrVideo"))), 0,
		wsChild|wsVisible|wsClipKids, 0, 0, 100, 100, hw, 0, inst, 0)
	p.video = vw
	// the floating control bar used in fullscreen: a translucent popup owned by the player window
	ov, _, _ := pCreateW.Call(wsExLayered|wsExTool|wsExNoAct, uintptr(unsafe.Pointer(utf16p("SwiftTorrBar"))), 0,
		wsPopup, 0, 0, 100, 100, hw, 0, inst, 0)
	p.overlay = ov
	if ov != 0 {
		pLayered.Call(ov, 0, 228, lwaAlpha)
	}
	if pDpiWin.Find() == nil {
		if d, _, _ := pDpiWin.Call(hw); d != 0 {
			p.scale = float64(d) / 96
		}
	}
	p.placeInWorkArea()
	p.makeFonts()
	p.layout()
	pShowWin.Call(hw, swShow)
	pForeWnd.Call(hw)
	pSetTmr.Call(hw, timerUI, 200, 0)
	return nil
}

// placeInWorkArea sizes the window to a 16:9 video plus the control bar, inside the monitor's
// work area (never under the taskbar), centred.
func (p *uiPlayer) placeInWorkArea() {
	var wa rect
	hm, _, _ := pMonFrom.Call(p.hwnd, monDefaultNearest)
	mi := monitorInfo{}
	mi.size = uint32(unsafe.Sizeof(mi))
	if r, _, _ := pMonInfo.Call(hm, uintptr(unsafe.Pointer(&mi))); r != 0 {
		wa = mi.work
	} else {
		pSysPar.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	}
	aw, ah := wa.r-wa.l, wa.b-wa.t
	var wr, cr rect
	pGetRect.Call(p.hwnd, uintptr(unsafe.Pointer(&wr)))
	pGetCli.Call(p.hwnd, uintptr(unsafe.Pointer(&cr)))
	fw, fh := (wr.r-wr.l)-(cr.r-cr.l), (wr.b-wr.t)-(cr.b-cr.t)
	maxW, maxH := int32(float64(aw)*0.86), int32(float64(ah)*0.9)
	vw := min(maxW-fw, p.px(1280))
	vh := vw * 9 / 16
	if vh+p.ctrlH()+fh > maxH {
		vh = maxH - p.ctrlH() - fh
		vw = vh * 16 / 9
	}
	w, h := vw+fw, vh+p.ctrlH()+fh
	x, y := wa.l+(aw-w)/2, wa.t+(ah-h)/2
	pSetPos.Call(p.hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoZ|swpNoAct)
}

func (p *uiPlayer) makeFonts() {
	mk := func(px, weight int) uintptr {
		f, _, _ := pCreateFont.Call(uintptr(-int(float64(px)*p.scale)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16p("Segoe UI"))))
		return f
	}
	if p.font != 0 {
		pDelObj.Call(p.font)
		pDelObj.Call(p.small)
	}
	p.font, p.small = mk(15, 500), mk(13, 400)
}

func (p *uiPlayer) freeGDI() {
	for _, b := range p.brushes {
		pDelObj.Call(b)
	}
	if p.font != 0 {
		pDelObj.Call(p.font)
		pDelObj.Call(p.small)
	}
}

// loadAppIcon builds the window icon from the embedded multi-size ICO (PNG entries).
func loadAppIcon() uintptr {
	d := iconICO
	if len(d) < 6 {
		return 0
	}
	n := int(binary.LittleEndian.Uint16(d[4:]))
	best, bestW := -1, 0
	for i := 0; i < n && 6+16*i+16 <= len(d); i++ {
		w := int(d[6+16*i])
		if w == 0 {
			w = 256
		}
		if w <= 48 && w > bestW {
			best, bestW = i, w
		}
	}
	if best < 0 {
		return 0
	}
	e := d[6+16*best:]
	size, off := int(binary.LittleEndian.Uint32(e[8:])), int(binary.LittleEndian.Uint32(e[12:]))
	if off+size > len(d) {
		return 0
	}
	h, _, _ := pIconRes.Call(uintptr(unsafe.Pointer(&d[off])), uintptr(size), 1, 0x00030000, uintptr(bestW), uintptr(bestW), 0)
	return h
}

// open (re)starts playback in this window.
func (p *uiPlayer) open(j playJob) error {
	if p.vp != nil {
		p.reportPos()
		p.stopCurrent()
	}
	vp, err := p.lib.newPlayer(j.url, p.video, j.opts...)
	if err != nil {
		return err
	}
	p.vp, p.health, p.onPos, p.pendingSeek, p.lastPos = vp, j.health, j.onPos, j.startMs, time.Now()
	p.quals, p.qualCur, p.switchQual = j.quals, j.qualCur, j.switchQual
	p.evState.Store(0)
	p.buffering.Store(-1)
	p.started, p.lastHealth, p.rateEMA, p.aheadSec = time.Now(), time.Time{}, 0, 0
	p.smartWait, p.smartOff, p.waitETA, p.userPaused, p.smartDone = false, time.Time{}, 0, false, time.Time{}
	p.evs = vp.watch(func(pct float32) { p.buffering.Store(int32(pct * 10)) }, func(t int) { p.evState.Store(int32(t)) })
	vp.play()
	vp.setVolume(lastVol)
	vp.setMute(p.muted)
	p.title = j.title
	p.peekHide()
	if p.pk != nil {
		p.pk.stop()
	}
	hw := p.hwnd
	p.pk = newPeeker(p.lib, j.url, j.title, j.opts, func() { pPostMsg.Call(hw, wmPeekReady, 0, 0) })
	wt := j.title + " — SwiftTorr"
	if privateMode.Load() {
		wt = "SwiftTorr" // nothing about what is playing in the title bar or taskbar
	}
	pSetText.Call(p.hwnd, uintptr(unsafe.Pointer(utf16p(wt))))
	p.refresh()
	return nil
}

// stopCurrent detaches the running player and tears it down on a worker (it can block on the net).
func (p *uiPlayer) stopCurrent() {
	vp, evs := p.vp, p.evs
	p.vp, p.evs = nil, nil
	if evs != nil {
		evs.detach()
	}
	if vp != nil {
		go vp.stopAndRelease()
	}
}

func (p *uiPlayer) px(v int) int32 { return int32(float64(v) * p.scale) }

// ctrlH is the control bar's height; barH is how much of the window it takes (none in
// fullscreen, where it floats over the video).
func (p *uiPlayer) ctrlH() int32 { return p.px(78) }
func (p *uiPlayer) barH() int32 {
	if p.fullscreen {
		return 0
	}
	return p.ctrlH()
}

func clientOf(h uintptr) rect {
	var r rect
	pGetCli.Call(h, uintptr(unsafe.Pointer(&r)))
	return r
}

func (p *uiPlayer) layout() {
	r := clientOf(p.hwnd)
	pMove.Call(p.video, 0, 0, uintptr(r.r), uintptr(max(r.b-p.barH(), 1)), 1)
}

// refresh repaints whichever bar is showing.
func (p *uiPlayer) refresh() {
	if p.fullscreen {
		if p.overlay != 0 {
			pInval.Call(p.overlay, 0, 0)
		}
		return
	}
	r := clientOf(p.hwnd)
	r.t = r.b - p.barH()
	pInval.Call(p.hwnd, uintptr(unsafe.Pointer(&r)), 0)
}

// barHost is the window that currently shows the controls, and the bar's top inside it.
func (p *uiPlayer) barHost() (h uintptr, top int32) {
	if p.fullscreen {
		return p.overlay, 0
	}
	return p.hwnd, clientOf(p.hwnd).b - p.barH()
}

// ---- control layout in bar-local coordinates (0,0 = top-left of the bar) ----

const (
	hNone = iota - 1
	hBack
	hPlay
	hFwd
	hMute
	hVol
	hAudio
	hSubs
	hFull
	hQual
	hSeek
	hCount
)

type areas [hCount]rect

func (p *uiPlayer) areasFor(w int32) areas {
	var a areas
	s := p.px
	a[hSeek] = rect{s(70), s(10), w - s(70), s(26)}
	y, btn, x := s(34), s(36), s(12)
	a[hBack] = rect{x, y, x + btn, y + btn}
	x += btn + s(2)
	a[hPlay] = rect{x, y, x + s(44), y + btn}
	x += s(44) + s(2)
	a[hFwd] = rect{x, y, x + btn, y + btn}
	rx := w - s(12)
	a[hFull] = rect{rx - btn, y, rx, y + btn}
	rx -= btn + s(6)
	a[hSubs] = rect{rx - s(86), y, rx, y + btn}
	rx -= s(86) + s(4)
	a[hAudio] = rect{rx - s(62), y, rx, y + btn}
	if p.hasQuals() { // web videos with a choice of qualities
		rx -= s(62) + s(4)
		a[hQual] = rect{rx - s(74), y, rx, y + btn}
		rx -= s(74) + s(14)
	} else {
		rx -= s(62) + s(14)
	}
	a[hVol] = rect{rx - s(84), y + s(10), rx, y + s(26)}
	rx -= s(84) + s(6)
	a[hMute] = rect{rx - btn, y, rx, y + btn}
	return a
}

func (p *uiPlayer) barWidth() int32 {
	h, _ := p.barHost()
	return clientOf(h).r
}

func in(r rect, x, y int32) bool { return x >= r.l && x < r.r && y >= r.t && y < r.b }

func (p *uiPlayer) hit(x, y int32) int {
	a := p.areasFor(p.barWidth())
	for i := 0; i < hCount; i++ {
		rr := a[i]
		if i == hSeek || i == hVol { // generous vertical grab area
			rr.t -= p.px(6)
			rr.b += p.px(6)
		}
		if in(rr, x, y) {
			return i
		}
	}
	return hNone
}

// ---- painting ----

func (p *uiPlayer) brush(c uintptr) uintptr {
	if b, ok := p.brushes[c]; ok {
		return b
	}
	b, _, _ := pSolidBrush.Call(c)
	p.brushes[c] = b
	return b
}

func (p *uiPlayer) fill(dc uintptr, r rect, c uintptr) {
	pFillR.Call(dc, uintptr(unsafe.Pointer(&r)), p.brush(c))
}

func (p *uiPlayer) shape(dc, c uintptr, draw func()) {
	old, _, _ := pSelObj.Call(dc, p.brush(c))
	pen, _, _ := pStockObj.Call(nullPen)
	oldPen, _, _ := pSelObj.Call(dc, pen)
	draw()
	pSelObj.Call(dc, old)
	pSelObj.Call(dc, oldPen)
}

func (p *uiPlayer) rrect(dc uintptr, r rect, rad int32, c uintptr) {
	p.shape(dc, c, func() {
		pRoundRect.Call(dc, uintptr(r.l), uintptr(r.t), uintptr(r.r+1), uintptr(r.b+1), uintptr(rad), uintptr(rad))
	})
}

func (p *uiPlayer) circle(dc uintptr, cx, cy, rad int32, c uintptr) {
	p.shape(dc, c, func() { pEllipse.Call(dc, uintptr(cx-rad), uintptr(cy-rad), uintptr(cx+rad), uintptr(cy+rad)) })
}

func (p *uiPlayer) poly(dc, c uintptr, pts ...point) {
	p.shape(dc, c, func() { pPolygon.Call(dc, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts))) })
}

func (p *uiPlayer) text(dc uintptr, s string, r rect, flags, col, font uintptr) {
	pSetTxtCol.Call(dc, col)
	pSelObj.Call(dc, font)
	pDrawT.Call(dc, uintptr(unsafe.Pointer(utf16p(s))), ^uintptr(0), uintptr(unsafe.Pointer(&r)), flags|dtSingle|dtVCenter|dtNoPrefix|dtEllipsis)
}

func fmtTime(ms int64) string {
	s := max(ms, 0) / 1000
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func fmtWait(sec float64) string {
	switch {
	case sec < 60:
		return fmt.Sprintf("%ds", int(sec)+1)
	case sec < 3600:
		return fmt.Sprintf("%dm %ds", int(sec)/60, int(sec)%60)
	default:
		return fmt.Sprintf("%dh %dm", int(sec)/3600, int(sec)/60%60)
	}
}

type view struct {
	cur, length int64
	state       int
}

func (p *uiPlayer) view() view {
	if p.vp == nil {
		return view{}
	}
	return view{cur: p.vp.timeMs(), length: p.vp.lengthMs(), state: p.vp.state()}
}

// paintBar draws the controls into hdc at y=top, width w, double-buffered.
func (p *uiPlayer) paintBar(hdc uintptr, top, w int32) {
	h := p.ctrlH()
	if w <= 0 || h <= 0 {
		return
	}
	mdc, _, _ := pCreateDC.Call(hdc)
	bmp, _, _ := pCreateBmp.Call(hdc, uintptr(w), uintptr(h))
	oldBmp, _, _ := pSelObj.Call(mdc, bmp)
	pSetBk.Call(mdc, 1)
	defer func() {
		pBitBlt.Call(hdc, 0, uintptr(top), uintptr(w), uintptr(h), mdc, 0, 0, srcCopy)
		pSelObj.Call(mdc, oldBmp)
		pDelObj.Call(bmp)
		pDelDC.Call(mdc)
	}()
	a := p.areasFor(w)
	s := p.px
	p.fill(mdc, rect{0, 0, w, h}, colBar)
	p.fill(mdc, rect{0, 0, w, 1}, colLine)
	v := p.view()

	// seek row: elapsed, track with buffered-ahead and played parts, total
	shown := v.cur
	if p.drag == 1 && v.length > 0 {
		shown = int64(p.dragFrac * float64(v.length))
	}
	p.text(mdc, fmtTime(shown), rect{s(8), a[hSeek].t - s(4), a[hSeek].l - s(10), a[hSeek].b + s(4)}, dtRight, colText, p.small)
	p.text(mdc, fmtTime(v.length), rect{a[hSeek].r + s(10), a[hSeek].t - s(4), w - s(8), a[hSeek].b + s(4)}, dtLeft, colDim, p.small)
	cy := (a[hSeek].t + a[hSeek].b) / 2
	track := rect{a[hSeek].l, cy - s(2), a[hSeek].r, cy + s(2)}
	p.rrect(mdc, track, s(4), colTrack)
	if v.length > 0 {
		tw := float64(track.r - track.l)
		at := func(ms int64) int32 {
			return track.l + int32(min(max(float64(ms)/float64(v.length), 0), 1)*tw)
		}
		if p.aheadSec > 0 {
			if bx := at(v.cur + int64(p.aheadSec*1000)); bx > at(v.cur)+1 {
				p.rrect(mdc, rect{at(v.cur), track.t, bx, track.b}, s(4), colBuf)
			}
		}
		fx := at(shown)
		if fx > track.l+1 {
			p.rrect(mdc, rect{track.l, track.t, fx, track.b}, s(4), colAccent)
		}
		knob := s(6)
		if p.hover == hSeek || p.drag == 1 {
			knob = s(8)
		}
		p.circle(mdc, fx, cy, knob, colText)
	}

	for _, i := range []int{hBack, hPlay, hFwd, hMute, hAudio, hSubs, hFull, hQual} {
		if i == hQual && !p.hasQuals() {
			continue
		}
		if p.hover == i {
			p.rrect(mdc, a[i], s(10), colHover)
		}
	}
	// play / pause
	pc := point{(a[hPlay].l + a[hPlay].r) / 2, (a[hPlay].t + a[hPlay].b) / 2}
	showPlay := p.vp == nil || p.smartWait || p.userPaused || v.state == stateStopped || v.state == stateEnded
	if showPlay {
		p.poly(mdc, colText, point{pc.x - s(6), pc.y - s(10)}, point{pc.x - s(6), pc.y + s(10)}, point{pc.x + s(11), pc.y})
	} else {
		p.rrect(mdc, rect{pc.x - s(8), pc.y - s(10), pc.x - s(3), pc.y + s(10)}, s(3), colText)
		p.rrect(mdc, rect{pc.x + s(3), pc.y - s(10), pc.x + s(8), pc.y + s(10)}, s(3), colText)
	}
	p.text(mdc, "↺10", a[hBack], dtCenter, colText, p.small)
	p.text(mdc, "10↻", a[hFwd], dtCenter, colText, p.small)
	// speaker
	sc := point{(a[hMute].l + a[hMute].r) / 2, (a[hMute].t + a[hMute].b) / 2}
	p.rrect(mdc, rect{sc.x - s(9), sc.y - s(3), sc.x - s(5), sc.y + s(3)}, 1, colText)
	p.poly(mdc, colText, point{sc.x - s(5), sc.y - s(3)}, point{sc.x + s(1), sc.y - s(8)}, point{sc.x + s(1), sc.y + s(8)}, point{sc.x - s(5), sc.y + s(3)})
	if p.muted || lastVol == 0 {
		p.poly(mdc, colBad, point{sc.x + s(4), sc.y - s(5)}, point{sc.x + s(6), sc.y - s(5)}, point{sc.x + s(10), sc.y + s(5)}, point{sc.x + s(8), sc.y + s(5)})
	} else {
		p.rrect(mdc, rect{sc.x + s(4), sc.y - s(2), sc.x + s(6), sc.y + s(2)}, 1, colText)
		if lastVol > 50 {
			p.rrect(mdc, rect{sc.x + s(8), sc.y - s(4), sc.x + s(10), sc.y + s(4)}, 1, colText)
		}
	}
	// volume slider
	vt := rect{a[hVol].l, (a[hVol].t+a[hVol].b)/2 - s(2), a[hVol].r, (a[hVol].t+a[hVol].b)/2 + s(2)}
	p.rrect(mdc, vt, s(4), colTrack)
	vol := lastVol
	if p.muted {
		vol = 0
	}
	vx := vt.l + int32(float64(vol)/100*float64(vt.r-vt.l))
	if vx > vt.l+1 {
		p.rrect(mdc, rect{vt.l, vt.t, vx, vt.b}, s(4), colText)
	}
	p.circle(mdc, vx, (vt.t+vt.b)/2, s(5), colText)
	p.text(mdc, "Audio", a[hAudio], dtCenter, colText, p.font)
	p.text(mdc, "Subtitles", a[hSubs], dtCenter, colText, p.font)
	if p.hasQuals() {
		p.text(mdc, p.quals[p.qualCur]+" ▾", a[hQual], dtCenter, colText, p.font)
	}
	// fullscreen glyph: four corners
	fc := a[hFull]
	cx, cy2, k, t, l := (fc.l+fc.r)/2, (fc.t+fc.b)/2, s(8), s(2), s(6)
	if p.fullscreen {
		k = s(6)
	}
	for _, q := range []rect{
		{cx - k, cy2 - k, cx - k + l, cy2 - k + t}, {cx - k, cy2 - k, cx - k + t, cy2 - k + l},
		{cx + k - l, cy2 - k, cx + k, cy2 - k + t}, {cx + k - t, cy2 - k, cx + k, cy2 - k + l},
		{cx - k, cy2 + k - t, cx - k + l, cy2 + k}, {cx - k, cy2 + k - l, cx - k + t, cy2 + k},
		{cx + k - l, cy2 + k - t, cx + k, cy2 + k}, {cx + k - t, cy2 + k - l, cx + k, cy2 + k},
	} {
		p.fill(mdc, q, colText)
	}
	st, col := p.status(v)
	if st == "" && p.fullscreen {
		st, col = p.title, colDim
	}
	if st != "" {
		p.text(mdc, st, rect{a[hFwd].r + s(14), a[hFwd].t, a[hMute].l - s(12), a[hFwd].b}, dtLeft, col, p.small)
	}
}

func (p *uiPlayer) status(v view) (string, uintptr) {
	if p.vp == nil {
		return "", colDim
	}
	if p.evState.Load() == evError || v.state == stateError {
		return "Can't play this stream — try another result", colBad
	}
	if p.smartWait {
		if p.waitETA > 0 {
			return fmt.Sprintf("Buffering ahead · ready in ~%s · your speed %.0f of the %.0f Mbit/s this video needs · Space to start now",
				fmtWait(p.waitETA), p.rateEMA*8/1e6, p.bitrate*8/1e6), colDim
		}
		return "Buffering ahead so it won't stop…", colDim
	}
	if b := p.buffering.Load(); b >= 0 && b < 1000 && v.state != statePaused {
		return fmt.Sprintf("Buffering %d%%", b/10), colDim
	}
	if p.pendingSeek > 0 {
		return "Resuming at " + fmtTime(p.pendingSeek) + "…", colDim
	}
	switch v.state {
	case 0, stateOpening:
		return "Connecting…", colDim
	case stateEnded:
		return "Finished — press Play to watch again", colDim
	}
	return "", colDim
}

// reportPos records how far the current title was watched (for Continue watching).
func (p *uiPlayer) reportPos() {
	if p.vp == nil || p.onPos == nil {
		return
	}
	if l, t := p.vp.lengthMs(), p.vp.timeMs(); l > 0 && t > 0 {
		cb := p.onPos
		go cb(t, l)
	}
	p.lastPos = time.Now()
}

// posTick applies a pending resume position once the stream plays, and saves the position
// every few seconds.
func (p *uiPlayer) posTick() {
	if p.vp == nil {
		return
	}
	if p.pendingSeek > 0 && p.vp.state() == statePlay && p.vp.lengthMs() > 0 {
		t := p.pendingSeek
		p.pendingSeek = 0
		p.seekTo(t)
	}
	if time.Since(p.lastPos) > 5*time.Second && p.pendingSeek == 0 {
		p.reportPos()
	}
}

// ---- smart buffering ----

// smartTick runs about once a second. It measures how far ahead of the playhead the download is
// and, when the connection is slower than the video, pauses once until enough is buffered to
// reach the end without stalling: (bitrate − speed) × time left.
func (p *uiPlayer) smartTick() {
	if p.vp == nil || p.health == nil || time.Since(p.lastHealth) < time.Second {
		return
	}
	p.lastHealth = time.Now()
	length, cur := p.vp.lengthMs(), p.vp.timeMs()
	if length <= 0 {
		return
	}
	frac := float64(cur) / float64(length)
	rate, ahead, flen, done, cache := p.health(frac)
	if flen <= 0 {
		return
	}
	bitrate := float64(flen) / (float64(length) / 1000)
	p.bitrate = bitrate
	remain := float64(length-cur) / 1000
	if done { // everything to the end is here: nothing can stall any more
		p.aheadSec = remain
		p.smartWait, p.waitETA = false, 0
		if !p.userPaused && p.vp.state() == statePaused {
			p.vp.setPause(false)
		}
		return
	}
	if p.rateEMA == 0 {
		p.rateEMA = rate
	} else {
		p.rateEMA = 0.75*p.rateEMA + 0.25*rate
	}
	p.aheadSec = float64(ahead) / bitrate
	need := min((bitrate-p.rateEMA)*remain*1.1, float64(flen)*(1-frac))
	if cache > 0 { // the reader fetches 70% of the cache ahead: wait for most of that, never more
		need = min(need, float64(cache)*0.6)
	}
	st := p.vp.state()
	if p.smartWait {
		if float64(ahead) >= need || (p.rateEMA >= bitrate*1.1 && p.aheadSec >= 15) {
			p.smartWait, p.waitETA, p.smartDone = false, 0, time.Now()
		} else {
			if p.rateEMA > 1 {
				p.waitETA = (need - float64(ahead)) / p.rateEMA
			}
			if st == statePlay {
				p.vp.setPause(true)
			}
			return
		}
	}
	// keep libvlc in the state the viewer asked for (a pause/resume issued while the stream is
	// still opening can be dropped or applied late)
	if !p.userPaused && st == statePaused {
		p.vp.setPause(false)
		return
	}
	if p.userPaused || time.Now().Before(p.smartOff) || time.Since(p.started) < 12*time.Second || st != statePlay || cur <= 0 {
		return
	}
	recent := time.Since(p.smartDone) < 90*time.Second
	if p.rateEMA < bitrate*0.97 && float64(ahead) < need && (p.aheadSec < 4 && !recent || p.aheadSec < 1) {
		p.smartWait = true
		p.vp.setPause(true)
	}
}

// ---- actions ----

func (p *uiPlayer) togglePause() {
	if p.vp == nil {
		return
	}
	if p.smartWait { // "play now anyway"
		p.smartWait, p.userPaused = false, false
		p.smartOff = time.Now().Add(3 * time.Minute)
		p.vp.setPause(false)
		p.refresh()
		return
	}
	switch p.vp.state() {
	case stateEnded, stateStopped:
		p.userPaused = false
		p.vp.setTimeMs(0)
		p.vp.play()
	default:
		p.userPaused = !p.userPaused
		p.vp.setPause(p.userPaused)
	}
	p.refresh()
}

func (p *uiPlayer) seekTo(t int64) {
	if p.vp == nil {
		return
	}
	if l := p.vp.lengthMs(); l > 0 && t > l-1000 {
		t = l - 1000
	}
	p.vp.setTimeMs(max(t, 0))
	p.lastHealth, p.aheadSec = time.Time{}, 0
	p.refresh()
}

func (p *uiPlayer) seekBy(ms int64) {
	if p.vp != nil && p.vp.seekable() {
		p.seekTo(p.vp.timeMs() + ms)
	}
}

func (p *uiPlayer) setVol(v int) {
	lastVol = min(max(v, 0), 100)
	p.muted = false
	if p.vp != nil {
		p.vp.setMute(false)
		p.vp.setVolume(lastVol)
	}
	p.refresh()
}

func (p *uiPlayer) toggleMute() {
	p.muted = !p.muted
	if p.vp != nil {
		p.vp.setMute(p.muted)
	}
	p.refresh()
}

func (p *uiPlayer) monitorRect() rect {
	hm, _, _ := pMonFrom.Call(p.hwnd, monDefaultNearest)
	mi := monitorInfo{}
	mi.size = uint32(unsafe.Sizeof(mi))
	pMonInfo.Call(hm, uintptr(unsafe.Pointer(&mi)))
	return mi.monitor
}

func (p *uiPlayer) toggleFullscreen() {
	p.peekHide()
	if !p.fullscreen {
		st, _, _ := pGetStyl.Call(p.hwnd, ^uintptr(15)) // GWL_STYLE (-16)
		p.savedStyle = st
		pGetRect.Call(p.hwnd, uintptr(unsafe.Pointer(&p.savedRect)))
		m := p.monitorRect()
		p.fullscreen = true
		pSetStyl.Call(p.hwnd, ^uintptr(15), wsPopup|wsVisible|wsClipKids|wsClipSibl)
		pSetPos.Call(p.hwnd, 0, uintptr(m.l), uintptr(m.t), uintptr(m.r-m.l), uintptr(m.b-m.t), swpFrame|swpNoZ)
		if p.overlay != 0 {
			pSetPos.Call(p.overlay, 0, uintptr(m.l), uintptr(m.b-p.ctrlH()), uintptr(m.r-m.l), uintptr(p.ctrlH()), swpNoZ|swpNoAct)
		}
		p.showOverlay()
	} else {
		p.fullscreen = false
		p.hideOverlay()
		p.setCursorHidden(false)
		pSetStyl.Call(p.hwnd, ^uintptr(15), p.savedStyle)
		r := p.savedRect
		pSetPos.Call(p.hwnd, 0, uintptr(r.l), uintptr(r.t), uintptr(r.r-r.l), uintptr(r.b-r.t), swpFrame|swpNoZ)
	}
	p.layout()
	p.refresh()
	pSetFoc.Call(p.hwnd)
}

// In fullscreen the bar appears on mouse movement and hides (with the cursor) after 2.5 s.
func (p *uiPlayer) showOverlay() {
	if !p.fullscreen || p.overlay == 0 {
		return
	}
	p.overlayUntil = time.Now().Add(2500 * time.Millisecond)
	if p.cursorHidden {
		p.setCursorHidden(false)
	}
	if v, _, _ := pIsVis.Call(p.overlay); v == 0 {
		pShowWin.Call(p.overlay, swShowNA)
	}
	pInval.Call(p.overlay, 0, 0)
}

func (p *uiPlayer) hideOverlay() {
	p.peekHide()
	if p.overlay != 0 {
		pShowWin.Call(p.overlay, swHide)
	}
}

func (p *uiPlayer) setCursorHidden(h bool) {
	p.cursorHidden = h
	if h {
		pSetCur.Call(0)
	} else {
		c, _, _ := pLoadCur.Call(0, 32512)
		pSetCur.Call(c)
	}
}

func (p *uiPlayer) overlayTick() {
	if !p.fullscreen {
		return
	}
	var pt point
	pCurPos.Call(uintptr(unsafe.Pointer(&pt)))
	if pt != p.lastCur {
		p.lastCur = pt
		p.showOverlay()
		return
	}
	m := p.monitorRect()
	overBar := pt.y >= m.b-p.ctrlH() && pt.x >= m.l && pt.x < m.r
	if overBar || p.drag != 0 || p.smartWait {
		p.overlayUntil = time.Now().Add(1500 * time.Millisecond)
		return
	}
	if time.Now().After(p.overlayUntil) {
		if v, _, _ := pIsVis.Call(p.overlay); v != 0 {
			p.hideOverlay()
		}
		if !p.cursorHidden {
			p.setCursorHidden(true)
		}
	}
}

// trackMenu shows the audio or subtitle choices and applies the pick.
func (p *uiPlayer) trackMenu(spu bool, host uintptr, anchor rect) {
	if p.vp == nil {
		return
	}
	list, cur := p.vp.tracks(spu)
	m, _, _ := pPopup.Call()
	defer pDestMn.Call(m)
	if len(list) == 0 {
		pAppend.Call(m, mfString|mfGrayed, 1, uintptr(unsafe.Pointer(utf16p("Not available yet"))))
	}
	for i, t := range list {
		name := t.Name
		if t.ID == -1 {
			name = "Off"
		}
		fl := uintptr(mfString)
		if t.ID == cur {
			fl |= mfChecked
		}
		pAppend.Call(m, fl, uintptr(1000+i), uintptr(unsafe.Pointer(utf16p(name))))
	}
	pt := point{anchor.l, anchor.t}
	pClient2.Call(host, uintptr(unsafe.Pointer(&pt)))
	// a popup menu only stays open if its owner is the foreground window (and the WM_NULL
	// afterwards is Microsoft's documented fix for menus that won't close)
	pForeWnd.Call(p.hwnd)
	id, _, _ := pTrack.Call(m, tpmReturn|tpmBottom, uintptr(pt.x), uintptr(pt.y), 0, p.hwnd, 0)
	pPostMsg.Call(p.hwnd, 0, 0, 0)
	if i := int(id) - 1000; id != 0 && i >= 0 && i < len(list) {
		p.vp.setTrack(spu, list[i].ID)
	}
}

func (p *uiPlayer) hasQuals() bool {
	return len(p.quals) > 1 && p.switchQual != nil && p.qualCur >= 0 && p.qualCur < len(p.quals)
}

// qualMenu lists a web video's qualities; a pick reloads the stream in that quality and resumes
// at the same position.
func (p *uiPlayer) qualMenu(host uintptr, anchor rect) {
	if p.vp == nil || !p.hasQuals() {
		return
	}
	m, _, _ := pPopup.Call()
	defer pDestMn.Call(m)
	for i, q := range p.quals {
		fl := uintptr(mfString)
		if i == p.qualCur {
			fl |= mfChecked
		}
		pAppend.Call(m, fl, uintptr(2000+i), uintptr(unsafe.Pointer(utf16p(q))))
	}
	pt := point{anchor.l, anchor.t}
	pClient2.Call(host, uintptr(unsafe.Pointer(&pt)))
	pForeWnd.Call(p.hwnd)
	id, _, _ := pTrack.Call(m, tpmReturn|tpmBottom, uintptr(pt.x), uintptr(pt.y), 0, p.hwnd, 0)
	pPostMsg.Call(p.hwnd, 0, 0, 0)
	i := int(id) - 2000
	if id == 0 || i < 0 || i >= len(p.quals) || i == p.qualCur {
		return
	}
	pos := p.vp.timeMs()
	if p.pendingSeek > 0 && pos <= 0 {
		pos = p.pendingSeek
	}
	sw := p.switchQual
	go func() {
		j, err := sw(i)
		if err != nil {
			return
		}
		j.startMs = pos
		// hand the job to this (open) window, as playEmbedded does for a running player
		plMu.Lock()
		if !plRunning {
			plMu.Unlock()
			return
		}
		select {
		case <-plJobs:
		default:
		}
		plJobs <- j
		h := plHwnd
		plMu.Unlock()
		pPostMsg.Call(h, wmOpenMedia, 0, 0)
	}()
}

func (p *uiPlayer) cycleTrack(spu bool) {
	if p.vp == nil {
		return
	}
	list, cur := p.vp.tracks(spu)
	if len(list) == 0 {
		return
	}
	next := 0
	for i, t := range list {
		if t.ID == cur {
			next = (i + 1) % len(list)
		}
	}
	p.vp.setTrack(spu, list[next].ID)
}

func (p *uiPlayer) seekFrac(x int32) float64 {
	a := p.areasFor(p.barWidth())[hSeek]
	return min(max(float64(x-a.l)/float64(a.r-a.l), 0), 1)
}

// bar input, in bar-local coordinates, from whichever window hosts the bar
func (p *uiPlayer) barDown(host uintptr, x, y int32) {
	a := p.areasFor(p.barWidth())
	_, top := p.barHost()
	a[hAudio].t += top
	a[hSubs].t += top
	a[hQual].t += top
	switch p.hit(x, y) {
	case hSeek:
		if p.vp != nil && p.vp.lengthMs() > 0 {
			p.drag, p.dragFrac = 1, p.seekFrac(x)
			pSetCap.Call(host)
		}
	case hVol:
		p.drag = 2
		pSetCap.Call(host)
		p.volAt(x)
	case hPlay:
		p.togglePause()
	case hBack:
		p.seekBy(-10000)
	case hFwd:
		p.seekBy(10000)
	case hMute:
		p.toggleMute()
	case hFull:
		p.toggleFullscreen()
	case hAudio:
		p.trackMenu(false, host, a[hAudio])
	case hSubs:
		p.trackMenu(true, host, a[hSubs])
	case hQual:
		p.qualMenu(host, a[hQual])
	}
	p.refresh()
}

func (p *uiPlayer) volAt(x int32) {
	a := p.areasFor(p.barWidth())[hVol]
	p.setVol(int(float64(x-a.l) / float64(a.r-a.l) * 100))
}

func (p *uiPlayer) barMove(x, y int32) {
	switch p.drag {
	case 1:
		p.dragFrac = p.seekFrac(x)
		p.peekShow(x)
	case 2:
		p.volAt(x)
	default:
		h := p.hit(x, y)
		if h == hSeek {
			p.peekShow(x)
		} else {
			p.peekHide()
		}
		if h == p.hover {
			return
		}
		p.hover = h
	}
	p.refresh()
}

func (p *uiPlayer) barLeave() {
	if p.drag == 0 {
		p.peekHide()
	}
	if p.hover != hNone && p.drag == 0 {
		p.hover = hNone
		p.refresh()
	}
}

func (p *uiPlayer) barUp() {
	if p.drag == 1 && p.vp != nil {
		if l := p.vp.lengthMs(); l > 0 {
			p.seekTo(int64(p.dragFrac * float64(l)))
		}
	}
	if p.drag != 0 {
		pRelCap.Call()
	}
	if p.drag == 1 && p.hover != hSeek {
		p.peekHide()
	}
	p.drag = 0
	p.refresh()
}

func (p *uiPlayer) key(vk uintptr) bool {
	shift, _, _ := pGetKey.Call(vkShift)
	ctrl, _, _ := pGetKey.Call(vkControl)
	step := int64(5000)
	if int16(shift) < 0 {
		step = 30000
	} else if int16(ctrl) < 0 {
		step = 60000
	}
	switch vk {
	case vkSpace, 'K':
		p.togglePause()
	case vkLeft:
		p.seekBy(-step)
	case vkRight:
		p.seekBy(step)
	case 'J':
		p.seekBy(-10000)
	case 'L':
		p.seekBy(10000)
	case vkUp:
		p.setVol(lastVol + 5)
	case vkDown:
		p.setVol(lastVol - 5)
	case 'M':
		p.toggleMute()
	case 'F', vkF11:
		p.toggleFullscreen()
	case vkEsc:
		if p.fullscreen {
			p.toggleFullscreen()
		}
	case 'A':
		p.cycleTrack(false)
	case 'S':
		p.cycleTrack(true)
	default:
		return false
	}
	p.showOverlay()
	return true
}

func (p *uiPlayer) close() {
	if p.closing {
		return
	}
	p.closing = true
	p.reportPos()
	p.peekHide()
	if p.pk != nil {
		p.pk.stop()
		p.pk = nil
	}
	p.hideOverlay()
	pShowWin.Call(p.hwnd, swHide)
	pKillTmr.Call(p.hwnd, timerUI)
	vp, evs := p.vp, p.evs
	p.vp, p.evs = nil, nil
	if evs != nil {
		evs.detach()
	}
	h := p.hwnd
	go func() {
		if vp != nil {
			vp.stopAndRelease()
		}
		pPostMsg.Call(h, wmReleased, 0, 0)
	}()
}

func lo16(v uintptr) int32 { return int32(int16(v & 0xffff)) }
func hi16(v uintptr) int32 { return int32(int16((v >> 16) & 0xffff)) }

func wheelVol(p *uiPlayer, wp uintptr) {
	d := int32(int16(wp >> 16))
	p.setVol(lastVol + int(d/120)*5)
	p.showOverlay()
}

func wndProc(hwnd, msg, wp, lp uintptr) uintptr {
	p := theP
	if p == nil || p.hwnd != hwnd {
		r, _, _ := pDefProc.Call(hwnd, msg, wp, lp)
		return r
	}
	switch msg {
	case wmPeekReady:
		if p.peekVisible() {
			p.peekPlace()
		}
		return 0
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBegin.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if !p.fullscreen {
			r := clientOf(hwnd)
			p.paintBar(hdc, r.b-p.barH(), r.r)
		}
		pEnd.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmSize:
		p.layout()
		p.refresh()
		return 0
	case wmGetMinMax:
		mm := (*[10]int32)(ptrOf(lp)) // ptMinTrackSize is at index 6,7
		mm[6], mm[7] = p.px(640), p.px(400)
		return 0
	case wmDpiChanged:
		p.scale = float64(wp&0xffff) / 96
		p.makeFonts()
		rc := (*rect)(ptrOf(lp))
		pSetPos.Call(hwnd, 0, uintptr(rc.l), uintptr(rc.t), uintptr(rc.r-rc.l), uintptr(rc.b-rc.t), swpNoZ|swpNoAct)
		return 0
	case wmTimer:
		if p.pk != nil && p.vp != nil { // the storyboard starts once the length is known
			if l := p.vp.lengthMs(); l > 0 {
				p.pk.length.Store(l)
			}
		}
		p.posTick()
		p.smartTick()
		p.overlayTick()
		p.refresh()
		return 0
	case wmLButtonDn, wmLDblClk:
		pSetFoc.Call(hwnd)
		if _, top := p.barHost(); !p.fullscreen && hi16(lp) >= top {
			p.barDown(hwnd, lo16(lp), hi16(lp)-top)
		}
		return 0
	case wmLButtonUp:
		p.barUp()
		return 0
	case wmMouseMove:
		if _, top := p.barHost(); !p.fullscreen {
			if hi16(lp) >= top || p.drag != 0 {
				p.barMove(lo16(lp), hi16(lp)-top)
			} else {
				p.barLeave()
			}
		}
		return 0
	case wmMouseWheel:
		wheelVol(p, wp)
		return 0
	case wmKeyDown, wmSysKeyDown:
		if p.key(wp) {
			return 0
		}
	case wmOpenMedia:
		select {
		case j := <-plJobs:
			if err := p.open(j); err != nil {
				pSetText.Call(hwnd, uintptr(unsafe.Pointer(utf16p(err.Error()))))
			}
		default:
		}
		if ic, _, _ := pIsIcon.Call(hwnd); ic != 0 {
			pShowWin.Call(hwnd, swRestore)
		}
		pForeWnd.Call(hwnd)
		return 0
	case wmClose:
		p.close()
		return 0
	case wmReleased:
		if p.overlay != 0 {
			pDestroy.Call(p.overlay)
		}
		pDestroy.Call(hwnd)
		return 0
	case wmDestroy:
		pPostQ.Call(0)
		return 0
	}
	r, _, _ := pDefProc.Call(hwnd, msg, wp, lp)
	return r
}

// vidProc handles input that lands on the video surface itself.
func vidProc(hwnd, msg, wp, lp uintptr) uintptr {
	p := theP
	if p != nil && p.video == hwnd {
		switch msg {
		case wmLButtonDn:
			pSetFoc.Call(p.hwnd)
			p.togglePause()
			p.showOverlay()
			return 0
		case wmLDblClk:
			p.togglePause() // the first click of the double click paused: undo, then toggle fullscreen
			p.toggleFullscreen()
			return 0
		case wmMouseMove:
			// Windows also sends WM_MOUSEMOVE when a window above appears or hides, so only a
			// real cursor movement (polled in overlayTick) shows the fullscreen bar.
			p.barLeave()
		case wmMouseWheel:
			wheelVol(p, wp)
			return 0
		case wmKeyDown:
			if p.key(wp) {
				return 0
			}
		case wmSetCursor:
			if p.cursorHidden {
				pSetCur.Call(0)
				return 1
			}
		}
	}
	r, _, _ := pDefProc.Call(hwnd, msg, wp, lp)
	return r
}

// barProc is the fullscreen floating control bar.
func barProc(hwnd, msg, wp, lp uintptr) uintptr {
	p := theP
	if p != nil && p.overlay == hwnd {
		switch msg {
		case wmEraseBkgnd:
			return 1
		case wmPaint:
			var ps paintStruct
			hdc, _, _ := pBegin.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			p.paintBar(hdc, 0, clientOf(hwnd).r)
			pEnd.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			return 0
		case wmLButtonDn, wmLDblClk:
			p.barDown(hwnd, lo16(lp), hi16(lp))
			p.showOverlay()
			return 0
		case wmLButtonUp:
			p.barUp()
			return 0
		case wmMouseMove:
			p.barMove(lo16(lp), hi16(lp))
			return 0
		case wmMouseWheel:
			wheelVol(p, wp)
			return 0
		case wmKeyDown:
			if p.key(wp) {
				return 0
			}
		}
	}
	r, _, _ := pDefProc.Call(hwnd, msg, wp, lp)
	return r
}
