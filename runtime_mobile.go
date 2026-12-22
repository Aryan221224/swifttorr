//go:build android || mobile

package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// yt-dlp is a Python program and needs ffmpeg for some streams; neither is part of Android. The
// app carries both, built for Android (by the Termux project, packaged by youtubedl-android):
// the programs as lib*.so in the app's library folder, the only place Android lets an app run
// programs from, and their libraries as archives that are unpacked once, here.

var (
	runtimeOnce  sync.Once
	runtimeReady = make(chan struct{})
	runtimeErr   error
	runtimeMu    sync.Mutex
	runtimeStep  = "waiting"
)

func setRuntimeStep(s string) { runtimeMu.Lock(); runtimeStep = s; runtimeMu.Unlock() }

func runtimeState() string { runtimeMu.Lock(); defer runtimeMu.Unlock(); return runtimeStep }

func prepareRuntime() {
	runtimeOnce.Do(func() {
		setRuntimeStep("unpacking")
		runtimeErr = unpackRuntime()
		if runtimeErr != nil {
			log.Printf("runtime: %v", runtimeErr)
			setRuntimeStep("failed: " + runtimeErr.Error())
		} else {
			setRuntimeStep("ready")
			go warmYtDlp()
		}
		close(runtimeReady)
	})
}

// warmYtDlp has Python compile yt-dlp once, so the first video opens quickly too.
func warmYtDlp() {
	if ytExec == nil || ytScript == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	t0 := time.Now()
	c, err := pythonCmd(ctx, ytScript, []string{"--version"})
	if err != nil {
		return
	}
	out, err := c.CombinedOutput()
	log.Printf("yt-dlp %s ready in %s (%v)", firstLine(strings.TrimSpace(string(out))), time.Since(t0).Round(time.Millisecond), err)
}

func waitRuntime(ctx context.Context) error {
	go prepareRuntime()
	select {
	case <-runtimeReady:
		return runtimeErr
	case <-ctx.Done():
		return errors.New("still setting up the video tools (first start): try again in a moment")
	}
}

func unpackRuntime() error {
	if mcfg.NativeDir != "" {
		for _, name := range []string{"python", "ffmpeg"} {
			if err := unpackOnce(filepath.Join(mcfg.NativeDir, "lib"+name+".zip.so"), filepath.Join(mcfg.RuntimeDir, name)); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		ytExec = pythonCmd
	}
	if mcfg.YtDlp != "" {
		return installYtDlp()
	}
	return nil
}

// installYtDlp copies the shipped yt-dlp to where it can update itself, unless a copy that came
// with this app version (or an update of it) is there already.
func installYtDlp() error {
	dst := filepath.Join(mcfg.RuntimeDir, "yt-dlp")
	st, err := os.Stat(mcfg.YtDlp)
	if err != nil {
		return err
	}
	stamp := fmt.Sprintf("%s-%d", mcfg.Version, st.Size())
	have, _ := os.ReadFile(dst + ".from")
	if string(have) != stamp || !fileExists(dst) {
		b, err := os.ReadFile(mcfg.YtDlp)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(mcfg.RuntimeDir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst+".tmp", b, 0o755); err != nil {
			return err
		}
		if err := os.Rename(dst+".tmp", dst); err != nil {
			return err
		}
		_ = os.WriteFile(dst+".from", []byte(stamp), 0o644)
	}
	ytScript = dst
	return nil
}

// unpackOnce unpacks archive into dst; the archive's size and date mark what is there.
func unpackOnce(archive, dst string) error {
	st, err := os.Stat(archive)
	if err != nil {
		return err
	}
	stamp := fmt.Sprintf("%d", st.Size())
	mark := filepath.Join(dst, ".unpacked")
	if b, err := os.ReadFile(mark); err == nil && string(b) == stamp {
		return nil
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if err := unzipTo(archive, dst); err != nil {
		return err
	}
	return os.WriteFile(mark, []byte(stamp), 0o644)
}

func unzipTo(archive, dst string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, f := range z.File {
		name := filepath.FromSlash(f.Name)
		if !filepath.IsLocal(strings.TrimSuffix(name, "/")) {
			return fmt.Errorf("bad path in archive: %s", f.Name)
		}
		p := filepath.Join(dst, name)
		mode := f.Mode()
		if mode.IsDir() {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		if mode&fs.ModeSymlink != 0 {
			b, err := io.ReadAll(io.LimitReader(r, 4096))
			r.Close()
			if err != nil {
				return err
			}
			if err := os.Symlink(string(b), p); err != nil && !os.IsExist(err) {
				return err
			}
			continue
		}
		w, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			r.Close()
			return err
		}
		_, err = io.Copy(w, r)
		r.Close()
		if e := w.Close(); err == nil {
			err = e
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func runtimeEnv() []string {
	py, ff := filepath.Join(mcfg.RuntimeDir, "python"), filepath.Join(mcfg.RuntimeDir, "ffmpeg")
	return append(os.Environ(),
		"LD_LIBRARY_PATH="+filepath.Join(py, "usr/lib")+":"+filepath.Join(ff, "usr/lib"),
		"PYTHONHOME="+filepath.Join(py, "usr"),
		"SSL_CERT_FILE="+filepath.Join(py, "usr/etc/tls/cert.pem"),
		"PYTHONUTF8=1",
		"HOME="+mcfg.RuntimeDir, "XDG_CACHE_HOME="+filepath.Join(mcfg.RuntimeDir, "cache"),
	)
}

var ytDirMu sync.Mutex

// ytUnpacked is yt-dlp as a folder instead of its one zip file: Python then keeps the compiled
// modules, and starts it in a fraction of the time. It follows the zip when that is updated.
func ytUnpacked(zipFile string) string {
	st, err := os.Stat(zipFile)
	if err != nil {
		return zipFile
	}
	ytDirMu.Lock()
	defer ytDirMu.Unlock()
	root := filepath.Join(mcfg.RuntimeDir, "ytdlp")
	dir := filepath.Join(root, fmt.Sprintf("%d-%d", st.Size(), st.ModTime().Unix()))
	if fileExists(filepath.Join(dir, "__main__.py")) {
		return dir
	}
	tmp := dir + ".tmp"
	_ = os.RemoveAll(tmp)
	if err := unzipTo(zipFile, tmp); err != nil || !fileExists(filepath.Join(tmp, "__main__.py")) {
		log.Printf("yt-dlp: unpacking: %v", err)
		_ = os.RemoveAll(tmp)
		return zipFile
	}
	if os.Rename(tmp, dir) != nil {
		return zipFile
	}
	old, _ := os.ReadDir(root)
	for _, d := range old {
		if d.Name() != filepath.Base(dir) {
			_ = os.RemoveAll(filepath.Join(root, d.Name()))
		}
	}
	return dir
}

// pythonCmd runs yt-dlp with the app's Python.
func pythonCmd(ctx context.Context, script string, args []string) (*exec.Cmd, error) {
	if err := waitRuntime(ctx); err != nil {
		return nil, err
	}
	if !slices.Contains(args, "-U") { // -U replaces the one-file program itself
		script = ytUnpacked(script)
	}
	a := []string{script, "--ffmpeg-location", filepath.Join(mcfg.NativeDir, "libffmpeg.so")}
	if p := ytProxy(); p != "" {
		a = append(a, "--proxy", p)
	}
	a = append(a, args...)
	c := exec.CommandContext(ctx, filepath.Join(mcfg.NativeDir, "libpython.so"), a...)
	c.Env = runtimeEnv()
	c.Dir = mcfg.RuntimeDir
	return c, nil
}

func ffmpegBin() (string, []string, error) {
	if mcfg.NativeDir == "" { // the PC test build: the system's ffmpeg
		p, err := exec.LookPath("ffmpeg")
		return p, os.Environ(), err
	}
	select {
	case <-runtimeReady:
	default:
		return "", nil, errors.New("video tools not unpacked yet")
	}
	return filepath.Join(mcfg.NativeDir, "libffmpeg.so"), runtimeEnv(), runtimeErr
}

func filePathOf(u string) string {
	if p, err := url.Parse(u); err == nil {
		return filepath.Clean(p.Path)
	}
	return strings.TrimPrefix(u, "file://")
}
