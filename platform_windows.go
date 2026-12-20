//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

func hideCmd(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	setExecState     = kernel32.NewProc("SetThreadExecutionState")
	getDiskFreeSpace = kernel32.NewProc("GetDiskFreeSpaceExW")
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

// keepAwake stops Windows from sleeping while downloads are active.
// SetThreadExecutionState is per-thread, so the caller must stay on one OS thread.
func keepAwake(on bool) {
	if on {
		setExecState.Call(uintptr(esContinuous | esSystemRequired))
	} else {
		setExecState.Call(uintptr(esContinuous))
	}
}

func freeDisk(dir string) int64 {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return -1
	}
	var free, total, totalFree uint64
	r, _, _ := getDiskFreeSpace.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)),
		uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&totalFree)))
	if r == 0 {
		return -1
	}
	return int64(free)
}

func openPath(p string, reveal bool) error {
	if reveal {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			c := exec.Command("explorer.exe", "/select,"+filepath.Clean(p))
			return c.Start()
		}
	}
	c := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", filepath.Clean(p))
	hideCmd(c)
	return c.Start()
}

func openURLApp(url string) {
	for _, b := range []string{"msedge", "chrome"} {
		c := exec.Command("cmd", "/c", "start", "", b, "--app="+url, "--window-size=1100,720")
		hideCmd(c)
		if c.Run() == nil {
			return
		}
	}
	c := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	hideCmd(c)
	_ = c.Start()
}

// recyclePath moves a file or folder to the Recycle Bin (never deletes it outright: Windows
// asks first if it is too big for the bin). The path goes in through the environment, not the
// command line, so no name can be read as a command.
func recyclePath(p string) error {
	ps := `Add-Type -AssemblyName Microsoft.VisualBasic; $p=$env:SWT_RECYCLE; ` +
		`if(Test-Path -LiteralPath $p -PathType Container){[Microsoft.VisualBasic.FileIO.FileSystem]::DeleteDirectory($p,'OnlyErrorDialogs','SendToRecycleBin')}` +
		`else{[Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile($p,'OnlyErrorDialogs','SendToRecycleBin')}`
	c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	c.Env = append(os.Environ(), "SWT_RECYCLE="+filepath.Clean(p))
	hideCmd(c)
	if out, err := c.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return errors.New("couldn't move it to the Recycle Bin: " + firstLine(msg))
	}
	if _, err := os.Lstat(p); err == nil {
		return errors.New("it is still there (cancelled, or in use by another program)")
	}
	return nil
}

// bravePath finds Brave (system-wide or per-user install).
func bravePath() string {
	rel := filepath.Join("BraveSoftware", "Brave-Browser", "Application", "brave.exe")
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
		if base != "" {
			if p := filepath.Join(base, rel); fileExists(p) {
				return p
			}
		}
	}
	if p, err := exec.LookPath("brave.exe"); err == nil {
		return p
	}
	return ""
}

// openPrivate opens a web video's page in a Brave private window (nothing kept in history or
// cookies), or in the default browser when Brave isn't installed.
func openPrivate(url string) {
	if b := bravePath(); b != "" {
		if exec.Command(b, "--incognito", url).Start() == nil {
			return
		}
	}
	c := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	hideCmd(c)
	_ = c.Start()
}

func pickFolder(start string) string {
	ps := `Add-Type -AssemblyName System.Windows.Forms; $f=New-Object System.Windows.Forms.FolderBrowserDialog; ` +
		`$f.SelectedPath='` + strings.ReplaceAll(start, "'", "''") + `'; $f.ShowNewFolderButton=$true; ` +
		`if($f.ShowDialog() -eq 'OK'){[Console]::Out.Write($f.SelectedPath)}`
	c := exec.Command("powershell", "-NoProfile", "-STA", "-Command", ps)
	hideCmd(c)
	out, _ := c.Output()
	return strings.TrimSpace(string(out))
}

func regAdd(args ...string) error {
	c := exec.Command("reg", append([]string{"add"}, args...)...)
	hideCmd(c)
	return c.Run()
}

func regDel(args ...string) {
	c := exec.Command("reg", append([]string{"delete"}, args...)...)
	hideCmd(c)
	_ = c.Run()
}

// registerAssoc makes SwiftTorr the handler for magnet: links and .torrent files (current user only).
func registerAssoc() error {
	exe, _ := os.Executable()
	cmd := `"` + exe + `" "%1"`
	base := `HKCU\Software\Classes\`
	steps := [][]string{
		{base + `magnet`, "/ve", "/d", "URL:Magnet Link", "/f"},
		{base + `magnet`, "/v", "URL Protocol", "/d", "", "/f"},
		{base + `magnet\shell\open\command`, "/ve", "/d", cmd, "/f"},
		{base + `.torrent`, "/ve", "/d", "SwiftTorr.torrent", "/f"},
		{base + `SwiftTorr.torrent`, "/ve", "/d", "Torrent file", "/f"},
		{base + `SwiftTorr.torrent\DefaultIcon`, "/ve", "/d", exe + ",0", "/f"},
		{base + `SwiftTorr.torrent\shell\open\command`, "/ve", "/d", cmd, "/f"},
	}
	for _, s := range steps {
		if err := regAdd(s...); err != nil {
			return err
		}
	}
	return nil
}

const runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

func setAutostart(on bool) error {
	if on {
		exe, _ := os.Executable()
		return regAdd(runKey, "/v", "SwiftTorr", "/d", `"`+exe+`" --background`, "/f")
	}
	regDel(runKey, "/v", "SwiftTorr", "/f")
	return nil
}

func autostartEnabled() bool {
	c := exec.Command("reg", "query", runKey, "/v", "SwiftTorr")
	hideCmd(c)
	return c.Run() == nil
}

func toast(title, body string) {
	esc := func(s string) string { return strings.NewReplacer("'", "''", "<", "", ">", "", "&", "and").Replace(s) }
	ps := `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType=WindowsRuntime] | Out-Null;` +
		`$x=[Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent('ToastText02');` +
		`$n=$x.GetElementsByTagName('text');$n.Item(0).AppendChild($x.CreateTextNode('` + esc(title) + `')) | Out-Null;` +
		`$n.Item(1).AppendChild($x.CreateTextNode('` + esc(body) + `')) | Out-Null;` +
		`$t=[Windows.UI.Notifications.ToastNotification]::new($x);` +
		`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe').Show($t)`
	c := exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command", ps)
	hideCmd(c)
	_ = c.Start()
}

// findVLC locates vlc.exe (registry install dir, the usual folders, then PATH).
func findVLC() string {
	var c []string
	for _, key := range []string{`HKLM\SOFTWARE\VideoLAN\VLC`, `HKLM\SOFTWARE\WOW6432Node\VideoLAN\VLC`, `HKCU\SOFTWARE\VideoLAN\VLC`} {
		out, err := exec.Command("reg", "query", key, "/v", "InstallDir").Output()
		if err != nil {
			continue
		}
		for _, ln := range strings.Split(string(out), "\n") {
			if i := strings.Index(ln, "REG_SZ"); i >= 0 {
				c = append(c, filepath.Join(strings.TrimSpace(ln[i+6:]), "vlc.exe"))
			}
		}
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "LOCALAPPDATA"} {
		if d := os.Getenv(env); d != "" {
			c = append(c, filepath.Join(d, "VideoLAN", "VLC", "vlc.exe"), filepath.Join(d, "Programs", "VideoLAN", "VLC", "vlc.exe"))
		}
	}
	for _, p := range c {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("vlc.exe"); err == nil {
		return p
	}
	return ""
}

func launchVLC(vlc, url string) error {
	// patient with slow starts: buffer a few seconds and reconnect if the link drops
	return exec.Command(vlc, "--http-reconnect", "--network-caching=5000", url).Start()
}
