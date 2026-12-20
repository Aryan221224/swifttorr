//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func hideCmd(c *exec.Cmd)                  {}
func keepAwake(on bool)                    {}
func registerAssoc() error                 { return nil }
func setAutostart(bool) error              { return nil }
func autostartEnabled() bool               { return false }
func toast(title, body string)             {}
func pickFolder(start string) string       { return "" }
func openURLApp(url string)                { _ = exec.Command("xdg-open", url).Start() }
func openPrivate(url string) {
	if exec.Command("brave-browser", "--incognito", url).Start() != nil {
		_ = exec.Command("xdg-open", url).Start()
	}
}
func openPath(p string, reveal bool) error { return exec.Command("xdg-open", p).Start() }
func recyclePath(p string) error           { return exec.Command("gio", "trash", p).Run() }

func freeDisk(dir string) int64 {
	var s syscall.Statfs_t
	if syscall.Statfs(dir, &s) != nil {
		return -1
	}
	return int64(s.Bavail) * int64(s.Bsize)
}

func findVLC() string {
	if p, err := exec.LookPath("vlc"); err == nil {
		return p
	}
	return ""
}

func launchVLC(vlc, url string) error {
	// patient with slow starts: buffer a few seconds and reconnect if the link drops
	return exec.Command(vlc, "--http-reconnect", "--network-caching=5000", url).Start()
}
