//go:build android || mobile

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Timeline peek on the phone: the frame at a point of the video, shown over the seek bar while it
// is dragged. As on Windows (thumb_windows.go) the nearest known frame shows at once, the exact
// one replaces it, and a storyboard fills the timeline in the background; frames of torrents are
// kept on disk (not in private mode). Here each frame is taken by the bundled ffmpeg.

const (
	peekW         = 400
	hoverTimeout  = 60 * time.Second
	boardTimeout  = 3 * time.Minute
	boardTorrent  = 32
	boardWeb      = 16
	peekMaxFrames = 1200
)

type peeker struct {
	url    string
	opts   []string
	web    bool
	local  bool
	dir    string
	hdr    bool
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	frames  map[int64][]byte // JPEG by time (ms)
	times   []int64
	pending int64

	length    atomic.Int64
	want      atomic.Int64
	wake      chan struct{}
	lastHover atomic.Int64
}

var reStreamKey = regexp.MustCompile(`/stream/([0-9a-fA-F]{40})/([^/?]+)`)

func newPeeker(url, title string, opts []string) *peeker {
	ctx, cancel := context.WithCancel(context.Background())
	pk := &peeker{url: url, opts: opts, local: strings.HasPrefix(url, "file:"), hdr: hdrTitleRe.MatchString(title), ctx: ctx, cancel: cancel,
		frames: map[int64][]byte{}, pending: -1, wake: make(chan struct{}, 1)}
	pk.want.Store(-1)
	if m := reStreamKey.FindStringSubmatch(url); m != nil && peekCacheDir != "" {
		pk.dir = filepath.Join(peekCacheDir, strings.ToLower(m[1])+"-"+m[2])
	} else if !pk.local {
		pk.web = true
	}
	go pk.loadDisk()
	go pk.hoverLoop()
	go pk.boardLoop()
	return pk
}

func (pk *peeker) stop() { pk.cancel() }

// adopt takes over the frames of the same video in another quality.
func (pk *peeker) adopt(old *peeker) {
	old.mu.Lock()
	f := make(map[int64][]byte, len(old.frames))
	for k, v := range old.frames {
		f[k] = v
	}
	old.mu.Unlock()
	for k, v := range f {
		pk.put(k, v, false)
	}
	pk.length.Store(old.length.Load())
}

// room: a web video has enough loaded that preview pictures may share the line (torrents have their
// own gate, see newGateReader).
func (pk *peeker) room() bool {
	if !pk.web {
		return true
	}
	i := strings.Index(pk.url, "/webrelay/")
	if i < 0 { // HLS, which the player loads itself: only on a line known to be fast
		return netSpeed.Load() == 0 || netSpeed.Load() > 1<<20
	}
	key, _, _ := strings.Cut(pk.url[i+len("/webrelay/"):], "?")
	relayMu.Lock()
	s := relays[key]
	relayMu.Unlock()
	wcMu.Lock()
	c := wcs[s]
	wcMu.Unlock()
	return c == nil || c.room()
}

func (pk *peeker) step() int64 { return max(2000, pk.length.Load()/1000) }

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func (pk *peeker) put(ms int64, b []byte, save bool) {
	pk.mu.Lock()
	if _, ok := pk.frames[ms]; !ok {
		if len(pk.times) >= peekMaxFrames {
			pk.mu.Unlock()
			return
		}
		i := sort.Search(len(pk.times), func(i int) bool { return pk.times[i] >= ms })
		pk.times = append(pk.times, 0)
		copy(pk.times[i+1:], pk.times[i:])
		pk.times[i] = ms
	}
	pk.frames[ms] = b
	pk.mu.Unlock()
	if save && pk.dir != "" && !privateMode.Load() {
		if os.MkdirAll(pk.dir, 0o755) == nil {
			tmp := filepath.Join(pk.dir, strconv.FormatInt(ms, 10)+".tmp")
			if os.WriteFile(tmp, b, 0o644) == nil {
				_ = os.Rename(tmp, filepath.Join(pk.dir, strconv.FormatInt(ms, 10)+".jpg"))
			}
		}
	}
}

func (pk *peeker) loadDisk() {
	if pk.dir == "" {
		return
	}
	ents, _ := os.ReadDir(pk.dir)
	for _, e := range ents {
		ms, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".jpg"), 10, 64)
		if err != nil || !strings.HasSuffix(e.Name(), ".jpg") {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(pk.dir, e.Name())); err == nil && len(b) > 100 {
			pk.put(ms, b, false)
		}
	}
}

func (pk *peeker) nearest(ms int64) ([]byte, int64) {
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

func (pk *peeker) has(ms, tol int64) bool {
	_, at := pk.nearest(ms)
	return at >= 0 && abs64(at-ms) <= tol
}

func (pk *peeker) request(ms int64) {
	pk.want.Store(ms)
	pk.lastHover.Store(time.Now().UnixMilli())
	select {
	case pk.wake <- struct{}{}:
	default:
	}
}

func (pk *peeker) loading(ms int64) bool {
	pk.mu.Lock()
	defer pk.mu.Unlock()
	return pk.pending >= 0 && abs64(pk.pending-ms) <= pk.step()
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
		if l := pk.length.Load(); l > 0 {
			b = min(b, max(l-1000, 0))
		}
		if pk.has(b, st/2) {
			continue
		}
		pk.mu.Lock()
		pk.pending = b
		pk.mu.Unlock()
		ok := pk.grab(1, b, hoverTimeout)
		pk.mu.Lock()
		pk.pending = -1
		pk.mu.Unlock()
		if !ok {
			select { // don't hammer a stream that gives no frame
			case <-pk.ctx.Done():
				return
			case <-time.After(1500 * time.Millisecond):
			}
			continue
		}
		select {
		case pk.wake <- struct{}{}:
		default:
		}
	}
}

func (pk *peeker) boardLoop() {
	sleep := func(d time.Duration) bool {
		select {
		case <-pk.ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	if !sleep(10 * time.Second) { // let playback start first
		return
	}
	most, fails := boardTorrent, 0
	if pk.web {
		most = boardWeb
	}
	for n := 8; n <= most; n *= 2 {
		for i := 0; i < n; i++ {
			for {
				l := pk.length.Load()
				busy := pk.loading(pk.want.Load()) || time.Now().UnixMilli()-pk.lastHover.Load() < 4000
				// on mobile data only the frames the viewer asks for are fetched
				if l > 0 && !busy && (pk.local || !metered.Load()) && pk.room() {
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
			if pk.grab(2, ms, boardTimeout) {
				fails = 0
			} else if fails++; fails >= 6 || !sleep(20*time.Second) {
				return
			}
		}
	}
}

func (pk *peeker) grab(mode int, ms int64, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(pk.ctx, timeout)
	defer cancel()
	t0 := time.Now()
	b, err := pk.frame(ctx, mode, ms)
	if pk.ctx.Err() != nil {
		return false
	}
	if err != nil {
		log.Printf("peek: frame at %ds (mode %d) failed after %s: %v", ms/1000, mode, time.Since(t0).Round(time.Millisecond), err)
		return false
	}
	pk.put(ms, b, true)
	return true
}

func (pk *peeker) source(mode int) string {
	if !strings.HasPrefix(pk.url, "http://127.0.0.1:") {
		return pk.url
	}
	sep := "?"
	if strings.Contains(pk.url, "?") {
		sep = "&"
	}
	return pk.url + sep + "peek=" + strconv.Itoa(mode)
}

// frame decodes the key frame at ms: raw BGRA for HDR titles (tone-mapped here), else JPEG.
func (pk *peeker) frame(ctx context.Context, mode int, ms int64) ([]byte, error) {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	for _, o := range pk.opts {
		if v, ok := strings.CutPrefix(o, ":http-user-agent="); ok {
			args = append(args, "-user_agent", v)
		} else if v, ok := strings.CutPrefix(o, ":http-referrer="); ok {
			args = append(args, "-referer", v)
		}
	}
	src := pk.source(mode)
	if pk.local {
		src = filePathOf(src)
	}
	args = append(args, "-skip_frame", "nokey", "-noaccurate_seek", "-ss", fmt.Sprintf("%.3f", float64(ms)/1000), "-i", src,
		"-map", "0:v:0", "-frames:v", "1", "-an", "-sn", "-dn", "-vf", fmt.Sprintf("scale=%d:-2", peekW))
	if pk.hdr {
		args = append(args, "-pix_fmt", "bgra", "-f", "rawvideo", "pipe:1")
	} else {
		args = append(args, "-pix_fmt", "yuvj420p", "-q:v", "4", "-f", "mjpeg", "pipe:1")
	}
	c, err := ffmpegCmd(ctx, args)
	if err != nil {
		return nil, err
	}
	var se bytes.Buffer
	c.Stderr = &se
	out, err := c.Output()
	if err != nil || len(out) < 100 {
		msg := strings.TrimSpace(se.String())
		if msg == "" && err != nil {
			msg = err.Error()
		}
		return nil, errors.New("no picture: " + firstLine(msg))
	}
	if !pk.hdr {
		return out, nil
	}
	h := len(out) / (peekW * 4)
	if h < 2 || h*peekW*4 != len(out) {
		return nil, errors.New("odd frame size")
	}
	t := &thumb{w: peekW, h: h, pix: out}
	toneMap(t)
	img := image.NewRGBA(image.Rect(0, 0, t.w, t.h))
	for i := 0; i+3 < len(t.pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = t.pix[i+2], t.pix[i+1], t.pix[i], 255
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func ffmpegCmd(ctx context.Context, args []string) (*exec.Cmd, error) {
	bin, env, err := ffmpegBin()
	if err != nil {
		return nil, err
	}
	c := exec.CommandContext(ctx, bin, args...)
	c.Env = env
	c.WaitDelay = 2 * time.Second
	return c, nil
}
