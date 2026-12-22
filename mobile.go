//go:build android || mobile

package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anacrolix/dht/v2"
)

// The Android app: the same engine, search, streaming and local API as on Windows, with its own
// touch UI (web/mobile.html). What only the system can do (notifications, the player screen,
// opening files, permissions) goes through bridge, which the app implements (bridge_android.go
// and Core.kt). The "mobile" build tag builds the same thing for a PC with a stand-in bridge
// (main_mobiledev.go), so the UI and API can be tested without a phone.

const mobileBuild = true

const appName = "SwiftTorr"

//go:embed web/mobile.html
var mobileHTML []byte

//go:embed web/mobile.js
var mobileJS []byte

//go:embed web/logo.png
var mobileLogo []byte

// mobileConfig is what the app passes at start.
type mobileConfig struct {
	ConfigDir   string `json:"configDir"`
	DownloadDir string `json:"downloadDir"` // default download folder
	StreamDir   string `json:"streamDir"`
	TmpDir      string `json:"tmpDir"`
	NativeDir   string `json:"nativeDir"`  // where libpython.so, libffmpeg.so and their archives are
	RuntimeDir  string `json:"runtimeDir"` // where the archives are unpacked
	YtDlp       string `json:"ytdlp"`      // the yt-dlp shipped with the app
	Port        int    `json:"port"`
	Version     string `json:"version"`
}

var mcfg mobileConfig

// bridge asks the app to do something and returns its answer (JSON).
var bridge = func(method string, arg []byte) []byte { return nil }

func bridgeCall(method string, arg, out any) error {
	b, err := json.Marshal(arg)
	if err != nil {
		return err
	}
	r := bridge(method, b)
	if len(r) == 0 {
		return nil
	}
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(r, &e) == nil && e.Error != "" {
		return errors.New(e.Error)
	}
	if out != nil {
		return json.Unmarshal(r, out)
	}
	return nil
}

var mobileDefaults = func(s *Settings) {
	s.DownloadDir = mcfg.DownloadDir
	s.StreamCacheMB = 1024
	s.MaxActive = 3
	s.MaxConns = 60
	s.SeedAfter = false // seeding costs battery and data: a choice in Settings
	s.WebQuality = "auto"
}

var (
	mMgr     *Manager
	mSrv     *Server
	mQuit    = make(chan struct{})
	mStarted sync.Mutex
)

type startInfo struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

// startMobile starts the engine and the local server; calling it again returns the running one.
func startMobile(cfg mobileConfig) (startInfo, error) {
	mStarted.Lock()
	defer mStarted.Unlock()
	if mSrv != nil {
		return startInfo{mSrv.port, mSrv.token}, nil
	}
	mcfg = cfg
	if err := os.MkdirAll(cfg.ConfigDir, 0o755); err != nil {
		return startInfo{}, err
	}
	openLog(filepath.Join(cfg.ConfigDir, "swifttorr.log"))
	debug.SetMemoryLimit(420 << 20)
	debug.SetGCPercent(60)
	_ = os.Setenv("HOME", cfg.ConfigDir)
	if cfg.TmpDir != "" {
		_ = os.MkdirAll(cfg.TmpDir, 0o755)
		_ = os.Setenv("TMPDIR", cfg.TmpDir)
	}
	if b, err := os.ReadFile(filepath.Join(cfg.ConfigDir, "netspeed")); err == nil && !metered.Load() {
		if n, _ := strconv.ParseInt(string(b), 10, 64); n > 0 {
			netSpeed.Store(n)
		}
	}
	streamRoot = cfg.StreamDir
	_ = os.RemoveAll(streamRoot) // caches of an earlier run that was killed
	if streamRoot != "" {
		_ = os.MkdirAll(streamRoot, 0o755)
	}
	minStreamCache = 192 << 20
	setupMobileNet()
	setupMobileHTTP()
	tuneClient = tuneMobileLookups
	indexPage = mobileHTML
	extraRoutes = mobileRoutes

	mgr, err := NewManager(cfg.ConfigDir, false)
	if err != nil {
		// a download folder that is gone (removed SD card, permission taken away) must not keep
		// the app from starting: go back to the default one
		log.Printf("start: %v; trying the default download folder", err)
		if resetDownloadDir(cfg) {
			mgr, err = NewManager(cfg.ConfigDir, false)
		}
		if err != nil {
			return startInfo{}, err
		}
	}
	port := cfg.Port
	if port <= 0 {
		port = 7676
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil { // another app has the port
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			mgr.Close()
			return startInfo{}, err
		}
		port = ln.Addr().(*net.TCPAddr).Port
	}
	mgr.OnNotify = toast
	mMgr = mgr
	mSrv = &Server{m: mgr, token: loadToken(cfg.ConfigDir), port: port,
		show: func() { _ = bridgeCall("show", nil, nil) }, quit: func() { _ = bridgeCall("quit", nil, nil) }}
	go func() { log.Println("serve:", mSrv.Serve(ln)) }()
	go prepareRuntime()
	go mobileLoop(mgr)
	go purgeTrash(mgr.DownloadDir())
	return startInfo{port, mSrv.token}, nil
}

func resetDownloadDir(cfg mobileConfig) bool {
	p := filepath.Join(cfg.ConfigDir, "state.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	var st map[string]any
	if json.Unmarshal(b, &st) != nil {
		return false
	}
	s, _ := st["settings"].(map[string]any)
	if s == nil || s["downloadDir"] == cfg.DownloadDir {
		return false
	}
	s["downloadDir"] = cfg.DownloadDir
	if b, err = json.Marshal(st); err != nil {
		return false
	}
	return os.WriteFile(p, b, 0o644) == nil
}

func stopMobile() {
	mStarted.Lock()
	defer mStarted.Unlock()
	if mMgr == nil {
		return
	}
	select {
	case <-mQuit:
	default:
		close(mQuit)
	}
	closePlays()
	mMgr.Close()
	mMgr, mSrv = nil, nil
}

// openLog keeps one log file of at most a few MB; crashes of the engine are written there too.
func openLog(p string) {
	if st, err := os.Stat(p); err == nil && st.Size() > 2<<20 {
		_ = os.Rename(p, p+".old")
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(f)
		_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	}
}

// ---- the background loop: notification, wake locks, Wi-Fi only ----

var metered atomic.Bool // the phone is on mobile data (or a metered Wi-Fi)

type mobileStatus struct {
	Down        float64 `json:"down"`
	Up          float64 `json:"up"`
	Downloading int     `json:"downloading"` // torrents and web videos
	Seeding     int     `json:"seeding"`
	Streaming   int     `json:"streaming"`
	Paused      int     `json:"paused"`
	Waiting     int     `json:"waiting"` // for Wi-Fi
	Watches     int     `json:"watches"`
	Progress    int     `json:"progress"` // percent over everything downloading, -1 unknown
	Name        string  `json:"name"`     // the one download, when there is just one
	Private     bool    `json:"private"`
}

func statusOf(m *Manager) mobileStatus {
	st := m.State()
	s := mobileStatus{Down: st.Down, Up: st.Up, Progress: -1, Private: st.Settings.Private}
	var size, done int64
	one := ""
	for _, t := range st.Torrents {
		switch {
		case t.StreamOnly:
			s.Streaming++
		case t.State == "downloading" || t.State == "metadata" || t.State == "queued":
			s.Downloading++
			size, done = size+t.Size, done+t.Done
			one = t.Name
		case t.State == "seeding":
			s.Seeding++
		case t.State == "paused":
			s.Paused++
		case t.State == "wifi":
			s.Waiting++
		}
	}
	var webPct float64
	web := 0
	for _, d := range WebDownloads() {
		switch d.State {
		case "downloading":
			s.Downloading++
			web++
			webPct += d.Progress
			one = d.Title
		case "waiting":
			s.Waiting++
		}
	}
	for _, w := range m.Watches() {
		if w.Status == "watching" {
			s.Watches++
		}
	}
	switch {
	case size > 0:
		s.Progress = int(float64(done) * 100 / float64(size))
	case web > 0:
		s.Progress = int(webPct * 100 / float64(web))
	}
	if s.Downloading == 1 && !s.Private {
		s.Name = one
	}
	return s
}

func mobileLoop(m *Manager) {
	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	var last mobileStatus
	first, n := true, 0
	dhtBusy := false
	for {
		select {
		case <-mQuit:
			return
		case <-tk.C:
		}
		blocked := m.Settings().WifiOnly && metered.Load()
		if netBlocked.Swap(blocked) != blocked {
			webNetChanged(m, blocked)
		}
		capUpload(m)
		_, _, _, fin := m.Pulse()
		for _, name := range fin {
			body := name
			if privateMode.Load() {
				body = "A download finished"
			}
			_ = bridgeCall("notify", map[string]any{"title": "Download complete", "body": body, "kind": "done"}, nil)
			_ = bridgeCall("scan", map[string]any{"path": filepath.Join(m.DownloadDir(), name)}, nil)
		}
		if n++; n%60 == 0 && netSpeed.Load() > 0 && !metered.Load() {
			_ = os.WriteFile(filepath.Join(mcfg.ConfigDir, "netspeed"), []byte(strconv.FormatInt(netSpeed.Load(), 10)), 0o600)
		}
		s := statusOf(m)
		// the peer finder (DHT) sends hundreds of small packets a second when left alone: quick while
		// something looks for peers, nearly quiet otherwise (battery, and VPNs that choke on it)
		if busy := s.Downloading+s.Streaming > 0; busy != dhtBusy || first {
			dhtBusy = busy
			if busy {
				dht.DefaultSendLimiter.SetLimit(50)
			} else {
				dht.DefaultSendLimiter.SetLimit(3)
			}
			dht.DefaultSendLimiter.SetBurst(10)
		}
		if first || s != last && (n%2 == 0 || s.Downloading != last.Downloading || s.Seeding != last.Seeding || s.Streaming != last.Streaming) {
			last, first = s, false
			_ = bridgeCall("status", s, nil)
		}
	}
}

var upCapped bool

// capUpload keeps uploads small while a torrent is being watched: a full uplink slows the download.
// (Some upload stays: people who get something back send more.) The user's own limit holds.
func capUpload(m *Manager) {
	st := m.State()
	streaming := false
	for _, t := range st.Torrents {
		if t.StreamOnly && t.Down > 0 && t.Progress < 1 {
			streaming = true
		}
	}
	user := st.Settings.UpKBps
	if !streaming {
		if upCapped {
			upCapped = false
			m.ul.SetLimit(kbToLimit(user))
			m.ul.SetBurst(burstFor(user))
		}
		return
	}
	kb := max(int(st.Down/1024/5), 48)
	if user > 0 {
		kb = min(kb, user)
	}
	upCapped = true
	m.ul.SetLimit(kbToLimit(kb))
	m.ul.SetBurst(burstFor(kb))
}

// webNetChanged stops running web downloads when mobile data takes over (Wi-Fi only), and starts
// them again when Wi-Fi is back.
func webNetChanged(m *Manager, blocked bool) {
	wdMu.Lock()
	var again []*WebDownload
	for i := 0; i < len(wdList); i++ {
		d := wdList[i]
		if blocked && d.State == "downloading" {
			d.State = "waiting"
			d.cancel()
		} else if !blocked && d.State == "waiting" {
			again = append(again, d)
			wdList = append(wdList[:i], wdList[i+1:]...)
			i--
		}
	}
	wdMu.Unlock()
	for _, d := range again {
		_, _ = StartWebDownload(m.DownloadDir(), d.Page, d.Title, d.Source, d.quality)
	}
}

// ---- what platform_windows.go does on a PC ----

func hideCmd(c *exec.Cmd)    {}
func openURLApp(url string)  { _ = bridgeCall("show", nil, nil) }
func openPrivate(url string) { _ = bridgeCall("private", map[string]string{"url": url}, nil) }
func pickFolder(string) string {
	return "" // the UI has its own folder browser (/api/m/dirs)
}
func registerAssoc() error { return bridgeCall("do", map[string]any{"what": "linkSettings"}, nil) }
func setAutostart(on bool) error {
	return bridgeCall("do", map[string]any{"what": "autostart", "on": on}, nil)
}
func autostartEnabled() bool {
	var v struct {
		Autostart bool `json:"autostart"`
	}
	_ = bridgeCall("info", nil, &v)
	return v.Autostart
}

func toast(title, body string) {
	_ = bridgeCall("notify", map[string]any{"title": title, "body": body, "kind": "info"}, nil)
}

func openPath(p string, reveal bool) error {
	st, err := os.Stat(p)
	if err != nil {
		return errors.New("it is no longer there")
	}
	return bridgeCall("open", map[string]any{"path": p, "dir": st.IsDir(), "reveal": reveal}, nil)
}

func freeDisk(dir string) int64 {
	var s syscall.Statfs_t
	if syscall.Statfs(dir, &s) != nil {
		return -1
	}
	return int64(s.Bavail) * int64(s.Bsize)
}

func findVLC() string {
	var v struct {
		VLC bool `json:"vlc"`
	}
	if bridgeCall("info", nil, &v) == nil && v.VLC {
		return "vlc"
	}
	return ""
}

func launchVLC(_, url string) error {
	return bridgeCall("vlc", map[string]string{"url": url}, nil)
}

// ---- the app's own API, on top of the shared one ----

func mobileRoutes(s *Server, mux *http.ServeMux) {
	h := func(pattern string, fn func(w http.ResponseWriter, r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, s.guard(func(w http.ResponseWriter, r *http.Request) {
			v, err := fn(w, r)
			if err != nil {
				fail(w, err, 400)
				return
			}
			if v == nil {
				v = map[string]bool{"ok": true}
			}
			writeJSON(w, v)
		}))
	}
	for _, a := range []struct {
		path, typ string
		data      []byte
	}{{"GET /m.js", "text/javascript; charset=utf-8", mobileJS}, {"GET /logo.png", "image/png", mobileLogo}} {
		mux.HandleFunc(a.path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", a.typ)
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(a.data)
		})
	}
	mux.HandleFunc("GET /img", s.guard(serveImage))
	h("GET /api/m/info", func(w http.ResponseWriter, r *http.Request) (any, error) {
		v := map[string]any{}
		_ = bridgeCall("info", nil, &v)
		v["version"] = mcfg.Version
		v["metered"] = metered.Load()
		v["runtime"] = runtimeState()
		return v, nil
	})
	h("GET /api/m/net", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]any{"down": dnsDown(), "vpn": onVPN.Load()}, nil
	})
	h("POST /api/m/do", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var arg map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&arg); err != nil {
			return nil, err
		}
		out := map[string]any{}
		if err := bridgeCall("do", arg, &out); err != nil {
			return nil, err
		}
		return out, nil
	})
	h("GET /api/m/dirs", func(w http.ResponseWriter, r *http.Request) (any, error) { return listDirs(r.URL.Query().Get("path")) })
	// inside a folder of the download folder
	h("GET /api/m/in", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := insideDownloads(s.m.DownloadDir(), r.URL.Query().Get("path"))
		if err != nil {
			return nil, err
		}
		es, err := listFolder(p, nil, false)
		if err != nil {
			return nil, errors.New("this folder can't be opened")
		}
		return map[string]any{"entries": es}, nil
	})
	h("POST /api/m/in", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := insideDownloads(s.m.DownloadDir(), r.URL.Query().Get("path"))
		if err != nil {
			return nil, err
		}
		switch r.URL.Query().Get("action") {
		case "play":
			v, err := bestVideo(p)
			if err != nil {
				return nil, err
			}
			return nil, playEmbedded(playJob{url: fileURL(v), title: strings.TrimSuffix(filepath.Base(v), filepath.Ext(v))})
		case "open":
			return nil, openPath(p, false)
		case "reveal":
			return nil, openPath(p, true)
		case "share":
			return nil, bridgeCall("share", map[string]string{"path": p}, nil)
		}
		return nil, errors.New("unknown action")
	})
	h("POST /api/m/mkdir", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := newDir(r.URL.Query().Get("path"), r.URL.Query().Get("name"))
		return map[string]string{"path": p}, err
	})
	h("GET /api/m/trash", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]any{"items": listTrash(s.m.DownloadDir()), "days": trashDays}, nil
	})
	h("POST /api/m/trash", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return nil, trashAction(s.m.DownloadDir(), r.URL.Query().Get("action"), r.URL.Query().Get("id"))
	})
	// a .torrent opened with the app: download it, or only stream it (stream=1)
	h("POST /api/m/add-file", func(w http.ResponseWriter, r *http.Request) (any, error) {
		b, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if err != nil {
			return nil, err
		}
		hash, err := s.m.AddTorrentBytes(b, r.URL.Query().Get("stream") == "1")
		if err != nil && err.Error() != "already added" {
			return nil, err
		}
		return map[string]any{"hash": hash, "added": err == nil}, nil
	})
	// hand a downloaded file to another app
	h("POST /api/m/share", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		var p string
		var err error
		if q.Get("hash") != "" {
			idx := -1
			if v := q.Get("idx"); v != "" {
				idx = atoi(v)
			}
			p, err = s.m.FilePath(q.Get("hash"), idx)
		} else {
			p, err = folderChild(s.m.DownloadDir(), q.Get("name"))
		}
		if err != nil {
			return nil, err
		}
		if st, err := os.Stat(p); err != nil {
			return nil, errors.New("not on the phone yet")
		} else if st.IsDir() {
			return nil, errors.New("open the folder and share the files inside it")
		}
		return nil, bridgeCall("share", map[string]string{"path": p}, nil)
	})
	h("POST /api/m/pause-all", func(w http.ResponseWriter, r *http.Request) (any, error) {
		s.m.PauseAll(r.URL.Query().Get("on") != "0")
		return nil, nil
	})
	h("POST /api/m/web-retry", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id := r.URL.Query().Get("id")
		for _, d := range WebDownloads() {
			if d.ID == id && d.State != "downloading" {
				WebDownloadAction(id, "remove")
				n, err := StartWebDownload(s.m.DownloadDir(), d.Page, d.Title, d.Source, d.quality)
				if err != nil {
					return nil, err
				}
				return map[string]string{"id": n.ID}, nil
			}
		}
		return nil, errors.New("no such download")
	})
	h("POST /api/m/web-share", func(w http.ResponseWriter, r *http.Request) (any, error) {
		for _, d := range WebDownloads() {
			if d.ID == r.URL.Query().Get("id") && d.Path != "" {
				if r.URL.Query().Get("play") == "1" {
					return nil, playEmbedded(playJob{url: fileURL(d.Path), title: d.Title})
				}
				return nil, bridgeCall("share", map[string]string{"path": d.Path}, nil)
			}
		}
		return nil, errors.New("the file is not there")
	})
}

// insideDownloads is the item at rel ("folder/sub/file") under the download folder; hidden items
// (the recycle bin, the stream cache) and anything outside are refused.
func insideDownloads(dir, rel string) (string, error) {
	p := dir
	for _, part := range strings.Split(rel, "/") {
		if strings.HasPrefix(part, ".") {
			return "", errors.New("not an item of the download folder")
		}
		var err error
		if p, err = folderChild(p, part); err != nil {
			return "", err
		}
		if st, err := os.Lstat(p); err != nil || st.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("not an item of the download folder")
		}
	}
	return p, nil
}

// checkDownloadDir refuses a download folder the app can't write to.
var checkDownloadDir = func(p string) error {
	if !writableDir(p) {
		return errors.New("Android doesn't let SwiftTorr save in this folder: choose one inside Download, or allow All files access in Settings")
	}
	return nil
}

// ---- folder browser ----

type dirList struct {
	Path     string         `json:"path"`
	Parent   string         `json:"parent"`
	Name     string         `json:"name"`
	Dirs     []string       `json:"dirs"`
	Writable bool           `json:"writable"`
	Free     int64          `json:"free"`
	Roots    []phoneStorage `json:"roots,omitempty"`
}

type phoneStorage struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func storages() []phoneStorage {
	var v struct {
		Storages []phoneStorage `json:"storages"`
	}
	_ = bridgeCall("info", nil, &v)
	return v.Storages
}

// listDirs lists the folders in path; "" lists the phone's storages. Only places inside a storage
// can be browsed.
func listDirs(path string) (dirList, error) {
	roots := storages()
	if path == "" {
		return dirList{Roots: roots, Dirs: []string{}}, nil
	}
	path = filepath.Clean(path)
	root := ""
	for _, r := range roots {
		if path == r.Path || strings.HasPrefix(path, r.Path+"/") {
			root = r.Path
		}
	}
	if root == "" {
		return dirList{}, errors.New("not on this phone's storage")
	}
	des, err := os.ReadDir(path)
	if err != nil {
		return dirList{}, errors.New("this folder can't be opened (Android keeps it closed, or the app needs the All files access permission)")
	}
	d := dirList{Path: path, Name: filepath.Base(path), Dirs: []string{}, Free: freeDisk(path), Writable: writableDir(path)}
	if path != root {
		d.Parent = filepath.Dir(path)
	}
	for _, r := range roots {
		if r.Path == path {
			d.Name = r.Name
		}
	}
	for _, de := range des {
		if de.IsDir() && !strings.HasPrefix(de.Name(), ".") {
			d.Dirs = append(d.Dirs, de.Name())
		}
	}
	sort.Slice(d.Dirs, func(i, j int) bool { return strings.ToLower(d.Dirs[i]) < strings.ToLower(d.Dirs[j]) })
	return d, nil
}

// writableDir tries it: permissions on phones are not what the file mode says.
func writableDir(p string) bool {
	t := filepath.Join(p, fmt.Sprintf("swifttorr-test-%d.tmp", time.Now().UnixNano()))
	f, err := os.Create(t)
	if err != nil {
		return false
	}
	_ = f.Close()
	return os.Remove(t) == nil
}

func newDir(parent, name string) (string, error) {
	if _, err := listDirs(parent); err != nil || parent == "" {
		return "", errors.New("choose a storage first")
	}
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, reBadNameChars) || strings.HasPrefix(name, ".") {
		return "", errors.New(`a folder name can't be empty, start with a dot, or contain < > : " / \ | ? *`)
	}
	p := filepath.Join(parent, name)
	if err := os.Mkdir(p, 0o755); err != nil {
		if os.IsExist(err) {
			return p, nil
		}
		return "", errors.New("the folder can't be created here")
	}
	return p, nil
}

// ---- calls from the app (Core.call in Core.kt) ----

func mobileCall(method string, arg []byte) (out any, err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("call %s: %v\n%s", method, r, debug.Stack())
			err = fmt.Errorf("internal error: %v", r)
		}
	}()
	switch method {
	case "start":
		var c mobileConfig
		if err := json.Unmarshal(arg, &c); err != nil {
			return nil, err
		}
		return startMobile(c)
	case "stop":
		stopMobile()
		return nil, nil
	case "net":
		var a struct {
			Metered bool `json:"metered"`
			VPN     bool `json:"vpn"`
			New     bool `json:"new"` // another network took over, or the VPN went on or off
		}
		_ = json.Unmarshal(arg, &a)
		if metered.Swap(a.Metered) != a.Metered {
			netSpeed.Store(0) // another line: measure again
		}
		onVPN.Store(a.VPN)
		if a.New {
			netChanged()
		}
		return nil, nil
	}
	m := mMgr
	if m == nil {
		return nil, errors.New("not started")
	}
	switch method {
	case "pauseAll":
		var a struct {
			On bool `json:"on"`
		}
		_ = json.Unmarshal(arg, &a)
		m.PauseAll(a.On)
		return nil, nil
	case "status":
		return statusOf(m), nil
	case "trim": // the system is short of memory
		debug.FreeOSMemory()
		return nil, nil
	}
	return playerCall(method, arg)
}

// mobileCallBytes is mobileCall for the native bridge: JSON in, JSON out ({"error": …} on failure).
func mobileCallBytes(method string, arg []byte) []byte {
	v, err := mobileCall(method, arg)
	if err != nil {
		v = map[string]string{"error": err.Error()}
	} else if v == nil {
		v = map[string]bool{"ok": true}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"error":"internal error"}`)
	}
	return b
}
