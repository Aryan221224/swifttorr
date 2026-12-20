//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// libvlc is a thin, cgo-free binding to VLC's playback engine (libvlc 3.x, LGPL). The DLLs and
// plugins ship in the "vlc" folder next to SwiftTorr.exe (a copy of an installed VLC's libvlc.dll,
// libvlccore.dll and plugins); an installed VLC is used if the folder is missing.
type libvlc struct {
	inst  uintptr
	procs map[string]*syscall.Proc
}

var (
	vlcOnce sync.Once
	vlcLib  *libvlc
	vlcErr  error
)

// vlcDir finds the folder that holds libvlc.dll, libvlccore.dll and plugins\.
func vlcDir() string {
	var cands []string
	if exe, err := os.Executable(); err == nil {
		cands = append(cands, filepath.Join(filepath.Dir(exe), "vlc"))
	}
	for _, e := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)"} {
		if p := os.Getenv(e); p != "" {
			cands = append(cands, filepath.Join(p, "VideoLAN", "VLC"))
		}
	}
	for _, d := range cands {
		if st, err := os.Stat(filepath.Join(d, "libvlc.dll")); err == nil && !st.IsDir() {
			if st, err := os.Stat(filepath.Join(d, "plugins")); err == nil && st.IsDir() {
				return d
			}
		}
	}
	return ""
}

// getLibVLC loads the engine once for the life of the process.
func getLibVLC() (*libvlc, error) {
	vlcOnce.Do(func() { vlcLib, vlcErr = loadLibVLC() })
	return vlcLib, vlcErr
}

func loadLibVLC() (*libvlc, error) {
	dir := vlcDir()
	if dir == "" {
		return nil, errors.New("the video player files are missing (the \"vlc\" folder next to SwiftTorr.exe)")
	}
	_ = os.Setenv("VLC_PLUGIN_PATH", filepath.Join(dir, "plugins"))
	if _, err := syscall.LoadDLL(filepath.Join(dir, "libvlccore.dll")); err != nil {
		return nil, fmt.Errorf("loading libvlccore: %w", err)
	}
	dll, err := syscall.LoadDLL(filepath.Join(dir, "libvlc.dll"))
	if err != nil {
		return nil, fmt.Errorf("loading libvlc: %w", err)
	}
	l := &libvlc{procs: map[string]*syscall.Proc{}}
	for _, n := range []string{
		"libvlc_new", "libvlc_release", "libvlc_set_user_agent",
		"libvlc_media_new_location", "libvlc_media_add_option", "libvlc_media_release",
		"libvlc_media_player_new_from_media", "libvlc_media_player_release",
		"libvlc_media_player_set_hwnd", "libvlc_media_player_play", "libvlc_media_player_set_pause",
		"libvlc_media_player_stop", "libvlc_media_player_get_state",
		"libvlc_media_player_get_time", "libvlc_media_player_set_time", "libvlc_media_player_get_length",
		"libvlc_media_player_is_seekable", "libvlc_media_player_event_manager",
		"libvlc_audio_get_volume", "libvlc_audio_set_volume", "libvlc_audio_get_mute", "libvlc_audio_set_mute",
		"libvlc_audio_get_track_description", "libvlc_audio_get_track", "libvlc_audio_set_track",
		"libvlc_video_get_spu_description", "libvlc_video_get_spu", "libvlc_video_set_spu",
		"libvlc_track_description_list_release",
		"libvlc_video_set_mouse_input", "libvlc_video_set_key_input",
		"libvlc_event_attach", "libvlc_event_detach",
		"libvlc_video_set_callbacks", "libvlc_video_set_format_callbacks", "libvlc_media_add_option_flag",
	} {
		p, err := dll.FindProc(n)
		if err != nil {
			return nil, fmt.Errorf("libvlc is the wrong version: %w", err)
		}
		l.procs[n] = p
	}
	args := []string{
		"--ignore-config", "--no-video-title-show", "--no-osd", "--no-snapshot-preview", "--no-stats",
		"--quiet", "--avcodec-hw=any", "--http-reconnect",
		"--network-caching=2000", "--file-caching=1500",
	}
	argv := make([]*byte, len(args))
	for i, a := range args {
		argv[i], _ = syscall.BytePtrFromString(a)
	}
	inst, _, _ := l.procs["libvlc_new"].Call(uintptr(len(args)), uintptr(unsafe.Pointer(&argv[0])))
	if inst == 0 {
		return nil, errors.New("the video engine could not start")
	}
	l.inst = inst
	ua, _ := syscall.BytePtrFromString("SwiftTorr")
	id, _ := syscall.BytePtrFromString("SwiftTorr")
	l.call("libvlc_set_user_agent", inst, uintptr(unsafe.Pointer(ua)), uintptr(unsafe.Pointer(id)))
	return l, nil
}

func (l *libvlc) call(name string, a ...uintptr) uintptr {
	r, _, _ := l.procs[name].Call(a...)
	return r
}

// vlcPlayer is one media player instance.
type vlcPlayer struct {
	l  *libvlc
	mp uintptr
}

// newPlayer creates a player for url that draws into the window hwnd. It does not start playing.
func (l *libvlc) newPlayer(url string, hwnd uintptr, extra ...string) (*vlcPlayer, error) {
	u, err := syscall.BytePtrFromString(url)
	if err != nil {
		return nil, err
	}
	m := l.call("libvlc_media_new_location", l.inst, uintptr(unsafe.Pointer(u)))
	if m == 0 {
		return nil, errors.New("can't open this stream")
	}
	defer l.call("libvlc_media_release", m)
	// SwiftTorr keeps the real buffer (the torrent read-ahead on disk), so VLC's own network
	// cache only has to cover the hop from 127.0.0.1: a short one starts and seeks faster. A big
	// prefetch buffer with large reads keeps up with 100+ Mbit/s 4K remuxes.
	opts := []string{":network-caching=2000", ":http-reconnect", ":avcodec-hw=any",
		":prefetch-buffer-size=131072", ":prefetch-read-size=1048576"}
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		// a web video comes straight from the site: a bigger network cache rides out its hiccups
		opts[0] = ":network-caching=5000"
	}
	for _, o := range opts {
		b, _ := syscall.BytePtrFromString(o)
		l.call("libvlc_media_add_option", m, uintptr(unsafe.Pointer(b)))
	}
	l.addTrusted(m, extra)
	mp := l.call("libvlc_media_player_new_from_media", m)
	if mp == 0 {
		return nil, errors.New("can't create the player")
	}
	p := &vlcPlayer{l: l, mp: mp}
	// the host window handles the mouse and keyboard itself
	l.call("libvlc_video_set_mouse_input", mp, 0)
	l.call("libvlc_video_set_key_input", mp, 0)
	l.call("libvlc_media_player_set_hwnd", mp, hwnd)
	return p, nil
}

func (p *vlcPlayer) play()            { p.l.call("libvlc_media_player_play", p.mp) }
func (p *vlcPlayer) setPause(on bool) { p.l.call("libvlc_media_player_set_pause", p.mp, b2u(on)) }
func (p *vlcPlayer) state() int       { return int(int32(p.l.call("libvlc_media_player_get_state", p.mp))) }
func (p *vlcPlayer) timeMs() int64    { return int64(p.l.call("libvlc_media_player_get_time", p.mp)) }
func (p *vlcPlayer) lengthMs() int64  { return int64(p.l.call("libvlc_media_player_get_length", p.mp)) }
func (p *vlcPlayer) seekable() bool {
	return p.l.call("libvlc_media_player_is_seekable", p.mp)&0xff != 0
}
func (p *vlcPlayer) setTimeMs(t int64) { p.l.call("libvlc_media_player_set_time", p.mp, uintptr(t)) }
func (p *vlcPlayer) volume() int       { return int(int32(p.l.call("libvlc_audio_get_volume", p.mp))) }
func (p *vlcPlayer) setVolume(v int)   { p.l.call("libvlc_audio_set_volume", p.mp, uintptr(v)) }
func (p *vlcPlayer) muted() bool       { return int32(p.l.call("libvlc_audio_get_mute", p.mp)) == 1 }
func (p *vlcPlayer) setMute(on bool)   { p.l.call("libvlc_audio_set_mute", p.mp, b2u(on)) }

// stop and release can block on a slow network, so callers run them off the UI thread.
func (p *vlcPlayer) stopAndRelease() {
	p.l.call("libvlc_media_player_stop", p.mp)
	p.l.call("libvlc_media_player_release", p.mp)
}

func b2u(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// vlcTrack is an audio or subtitle track.
type vlcTrack struct {
	ID   int
	Name string
}

func (p *vlcPlayer) tracks(spu bool) (list []vlcTrack, current int) {
	descFn, curFn := "libvlc_audio_get_track_description", "libvlc_audio_get_track"
	if spu {
		descFn, curFn = "libvlc_video_get_spu_description", "libvlc_video_get_spu"
	}
	current = int(int32(p.l.call(curFn, p.mp)))
	head := p.l.call(descFn, p.mp)
	for n := head; n != 0; n = readPtr(n + 16) {
		list = append(list, vlcTrack{ID: int(int32(readU32(n))), Name: cString(readPtr(n + 8))})
	}
	if head != 0 {
		p.l.call("libvlc_track_description_list_release", head)
	}
	return
}

func (p *vlcPlayer) setTrack(spu bool, id int) {
	fn := "libvlc_audio_set_track"
	if spu {
		fn = "libvlc_video_set_spu"
	}
	p.l.call(fn, p.mp, uintptr(int32(id)))
}

// events: buffering progress and state changes, delivered on libvlc's own threads.
const (
	evBuffering = 259
	evPlaying   = 260
	evEnded     = 265
	evError     = 266
)

type vlcEvents struct {
	p    *vlcPlayer
	em   uintptr
	cb   uintptr
	list []int
}

// watchBuffering calls onBuffer(percent) as the cache fills, and onEvent(type) for the other events.
func (p *vlcPlayer) watch(onBuffer func(pct float32), onEvent func(t int)) *vlcEvents {
	cb := syscall.NewCallback(func(ev, _ uintptr) uintptr {
		t := int(int32(readU32(ev)))
		if t == evBuffering {
			onBuffer(readF32(ev + 16))
		} else {
			onEvent(t)
		}
		return 0
	})
	e := &vlcEvents{p: p, cb: cb, em: p.l.call("libvlc_media_player_event_manager", p.mp)}
	for _, t := range []int{evBuffering, evPlaying, evEnded, evError} {
		p.l.call("libvlc_event_attach", e.em, uintptr(t), cb, 0)
		e.list = append(e.list, t)
	}
	return e
}

func (e *vlcEvents) detach() {
	for _, t := range e.list {
		e.p.l.call("libvlc_event_detach", e.em, uintptr(t), e.cb, 0)
	}
}

// --- raw memory helpers (the track list and event structs are C memory) ---

func ptrOf(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }
func readU32(a uintptr) uint32       { return *(*uint32)(ptrOf(a)) }
func readPtr(a uintptr) uintptr      { return *(*uintptr)(ptrOf(a)) }
func readF32(a uintptr) float32      { return *(*float32)(ptrOf(a)) }

func cString(a uintptr) string {
	if a == 0 {
		return ""
	}
	var b []byte
	for i := uintptr(0); i < 512; i++ {
		c := *(*byte)(ptrOf(a + i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

// addTrusted adds media options libvlc 3 would otherwise ignore as "unsafe" when set per media
// (:http-user-agent and friends): a web video's server needs the site's headers.
func (l *libvlc) addTrusted(m uintptr, opts []string) {
	const trusted = 0x2 // libvlc_media_option_trusted
	for _, o := range opts {
		b, _ := syscall.BytePtrFromString(o)
		l.call("libvlc_media_add_option_flag", m, uintptr(unsafe.Pointer(b)), trusted)
	}
}
