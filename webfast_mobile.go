//go:build android || mobile

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// fastDownload saves a web video that is one plain file over several connections, going on by
// itself after breaks in the network. handled is false when the server doesn't send parts of a
// file: then the caller downloads it the plain way.
func fastDownload(ctx context.Context, d *WebDownload, s *webStream, path string) (handled bool, err error) {
	const seg, workers = int64(2 << 20), 5
	resp, err := webReq(ctx, s, 0, 0)
	if err != nil {
		return false, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	resp.Body.Close()
	var size int64
	if _, e := fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes 0-0/%d", &size); e != nil || resp.StatusCode != 206 || size <= 0 ||
		strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/") {
		return false, nil
	}
	if fr := freeDisk(downloadParent(path)); fr >= 0 && fr < size+(64<<20) {
		return true, fmt.Errorf("not enough free storage: this video needs %s", fmtRateSize(size))
	}
	path = freeName(path)
	part := path + ".part"
	f, err := os.Create(part)
	if err != nil {
		return true, err
	}
	ok := false
	defer func() {
		f.Close()
		if !ok {
			os.Remove(part)
		}
	}()
	n := int((size + seg - 1) / seg)
	var next, got atomic.Int64
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var once sync.Once
	var bad error
	stop := func(e error) { once.Do(func() { bad = e; cancel() }) }
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := next.Add(1) - 1
				if i >= int64(n) || ctx.Err() != nil {
					return
				}
				at, end := i*seg, min((i+1)*seg, size)
				for fails := 0; at < end; {
					m, err := fetchPart(ctx, s, f, at, end, &got)
					at += m
					if ctx.Err() != nil {
						return
					}
					if err == nil {
						continue
					}
					if m > 0 {
						fails = 0
					}
					if os.IsPermission(err) || strings.Contains(err.Error(), "no space") {
						stop(err)
						return
					}
					if fails++; fails > 25 {
						stop(err)
						return
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(min(time.Duration(fails)*700*time.Millisecond, 8*time.Second)):
					}
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	tk := time.NewTicker(700 * time.Millisecond)
	defer tk.Stop()
	last, lastAt, speed := int64(0), time.Now(), 0.0
	for run := true; run; {
		select {
		case <-done:
			run = false
		case <-tk.C:
		}
		g := got.Load()
		if dt := time.Since(lastAt).Seconds(); dt > 0.5 {
			now := float64(g-last) / dt
			if speed == 0 {
				speed = now
			} else {
				speed = speed*0.75 + now*0.25
			}
			last, lastAt = g, time.Now()
		}
		wdMu.Lock()
		d.Progress, d.Speed = float64(g)/float64(size), fmtRate(speed)
		d.ETA = ""
		if speed > 1 {
			d.ETA = (time.Duration(float64(size-g)/speed) * time.Second).Round(time.Second).String()
		}
		wdMu.Unlock()
	}
	if bad != nil {
		return true, bad
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if err := f.Close(); err != nil {
		return true, err
	}
	if err := os.Rename(part, path); err != nil {
		return true, err
	}
	ok = true
	wdMu.Lock()
	d.Path = path
	wdMu.Unlock()
	return true, nil
}

// fetchPart writes [at, end) of the video into f and returns how much of it arrived.
func fetchPart(ctx context.Context, s *webStream, f *os.File, at, end int64, got *atomic.Int64) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(20*time.Second, cancel)
	defer idle.Stop()
	resp, err := webReq(ctx, s, at, end-1)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return 0, httpErr(resp.StatusCode)
	}
	var n int64
	buf := make([]byte, 64<<10)
	for n < end-at {
		m, err := resp.Body.Read(buf[:min(int64(len(buf)), end-at-n)])
		if m > 0 {
			idle.Reset(15 * time.Second)
			if _, werr := f.WriteAt(buf[:m], at+n); werr != nil {
				return n, werr
			}
			n += int64(m)
			got.Add(int64(m))
		}
		if err != nil && n < end-at {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return n, err
		}
	}
	return n, nil
}

func downloadParent(p string) string {
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return "."
}

func fmtRateSize(n int64) string { return fmt.Sprintf("%.0f MB", float64(n)/(1<<20)) }

// freeName is path, or "name (2).mp4" and so on when that exists.
func freeName(path string) string {
	if !fileExists(path) {
		return path
	}
	base := strings.TrimSuffix(path, ".mp4")
	for i := 2; ; i++ {
		if p := fmt.Sprintf("%s (%d).mp4", base, i); !fileExists(p) {
			return p
		}
	}
}

func init() { webFast = fastDownload }
