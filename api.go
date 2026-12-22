package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anacrolix/torrent"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

//go:embed web/index.html
var indexHTML []byte

// indexPage is the UI served at /; extraRoutes adds a platform's own API (see mobile.go).
var (
	indexPage   = indexHTML
	extraRoutes func(*Server, *http.ServeMux)
)

type Server struct {
	m     *Manager
	token string
	port  int
	show  func() // open the UI window
	quit  func()
}

func loadToken(cfgDir string) string {
	p := filepath.Join(cfgDir, "token")
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
		return strings.TrimSpace(string(b))
	}
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	t := hex.EncodeToString(b)
	_ = os.WriteFile(p, []byte(t), 0o600)
	return t
}

// guard rejects requests not addressed to localhost (DNS rebinding) and
// requests without the secret token (cross-site requests to the local port).
func (s *Server) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil || (host != "127.0.0.1" && host != "localhost") {
			http.Error(w, "forbidden host", 403)
			return
		}
		tok := r.Header.Get("X-Token")
		if tok == "" {
			tok = r.URL.Query().Get("t")
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

var errAdultOff = errors.New("adult content is off: turn it on in Settings")

// webJob is the player job for web video full in quality ("auto" or a height). Progressive files
// go through the relay (site cookies, redirects, seeking); HLS plays directly. With more than one
// quality on offer, the player's Quality menu lists them and switches with the same job builder.
func (s *Server) webJob(full *webStream, quality, title string) (playJob, int) {
	st := full.pick(quality)
	job := playJob{url: st.URL, title: title, opts: st.vlcOptions()}
	if !isHLS(st.URL) {
		job = playJob{url: fmt.Sprintf("http://127.0.0.1:%d%s?t=%s", s.port, relayFor(st), s.token), title: title}
		if webHealth != nil {
			job.health = webHealth(st)
		}
	}
	job.auto = quality == "" || quality == "auto"
	if len(full.Quals) > 1 {
		job.quals = make([]string, len(full.Quals))
		for i, q := range full.Quals {
			job.quals[i] = q.Label
			if q.URL == st.URL {
				job.qualCur = i
			}
		}
		job.switchQual = func(i int) (playJob, error) {
			if i < 0 || i >= len(full.Quals) {
				return playJob{}, errors.New("no such quality")
			}
			v := "auto"
			if !full.Quals[i].Auto {
				v = strconv.Itoa(full.Quals[i].Height)
			}
			j, _ := s.webJob(full, v, title)
			return j, nil
		}
	}
	return job, st.Height
}

// folderBusy: the download folder's items a torrent is using (its top-level file or folder),
// and whether a web download is running (its partial file is in use).
func (s *Server) folderBusy() (map[string]bool, bool) {
	busy := map[string]bool{}
	for _, t := range s.m.State().Torrents {
		if !t.StreamOnly && t.Name != "" {
			busy[t.Name] = true
		}
	}
	web := false
	for _, d := range WebDownloads() {
		if d.State == "downloading" {
			web = true
		}
	}
	return busy, web
}

func fail(w http.ResponseWriter, err error, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil || (host != "127.0.0.1" && host != "localhost") {
			http.Error(w, "forbidden host", 403)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(indexPage)
	})
	if extraRoutes != nil {
		extraRoutes(s, mux)
	}
	mux.HandleFunc("GET /api/ping", s.guard(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]string{"app": "swifttorr"}) }))
	mux.HandleFunc("GET /api/state", s.guard(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.m.State()) }))
	mux.HandleFunc("GET /api/files", s.guard(func(w http.ResponseWriter, r *http.Request) {
		f, err := s.m.Files(r.URL.Query().Get("hash"))
		if err != nil {
			fail(w, err, 404)
			return
		}
		writeJSON(w, f)
	}))
	mux.HandleFunc("POST /api/add", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ URI string }
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		_ = json.Unmarshal(b, &req)
		// accept several links, one per line
		var added, dup int
		var last string
		var errs []string
		for _, line := range strings.Fields(strings.ReplaceAll(req.URI, ",", " ")) {
			h, err := s.m.AddURL(line)
			switch {
			case err == nil:
				added++
				last = h
			case err.Error() == "already added":
				dup++
				last = h
			default:
				errs = append(errs, err.Error())
			}
		}
		if added == 0 && dup == 0 {
			msg := "nothing to add"
			if len(errs) > 0 {
				msg = errs[0]
			}
			fail(w, fmt.Errorf("%s", msg), 400)
			return
		}
		writeJSON(w, map[string]any{"added": added, "duplicates": dup, "hash": last})
	}))
	// add a torrent for streaming only (search results: Stream / Play in VLC / Copy stream URL)
	mux.HandleFunc("POST /api/stream-add", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ URI string }
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		_ = json.Unmarshal(b, &req)
		h, err := s.m.AddStream(req.URI)
		if err != nil {
			fail(w, err, 400)
			return
		}
		writeJSON(w, map[string]any{"hash": h})
	}))
	mux.HandleFunc("POST /api/add-file", s.guard(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if err != nil {
			fail(w, err, 400)
			return
		}
		h, err := s.m.AddTorrentBytes(b)
		if err != nil && err.Error() != "already added" {
			fail(w, err, 400)
			return
		}
		writeJSON(w, map[string]any{"hash": h})
	}))
	mux.HandleFunc("POST /api/action", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Hashes []string `json:"hashes"`
			Action string   `json:"action"`
			Value  bool     `json:"value"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			fail(w, err, 400)
			return
		}
		for _, h := range req.Hashes {
			var err error
			switch req.Action {
			case "pause":
				err = s.m.SetPaused(h, true)
			case "resume":
				err = s.m.SetPaused(h, false)
			case "sequential":
				err = s.m.SetSequential(h, req.Value)
			case "recheck":
				err = s.m.Recheck(h)
			case "remove":
				err = s.m.Remove(h, false)
			case "removeFiles":
				err = s.m.Remove(h, true)
			default:
				err = fmt.Errorf("unknown action")
			}
			if err != nil {
				fail(w, err, 400)
				return
			}
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/select", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Hash string `json:"hash"`
			Skip []int  `json:"skip"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			fail(w, err, 400)
			return
		}
		if err := s.m.SetSkip(req.Hash, req.Skip); err != nil {
			fail(w, err, 400)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/settings", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var st Settings
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&st); err != nil {
			fail(w, err, 400)
			return
		}
		if err := s.m.UpdateSettings(st); err != nil {
			fail(w, err, 400)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("GET /api/search", s.guard(func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		if q == "" {
			fail(w, fmt.Errorf("empty query"), 400)
			return
		}
		unsafe := s.m.safeSearchOff()
		res, errs, hidden := SearchCount(SearchOpts{Query: q, Type: r.URL.Query().Get("type"), More: r.URL.Query().Get("more") == "1", Unsafe: unsafe, Web: r.URL.Query().Get("web")})
		if res == nil {
			res = []Result{}
		}
		writeJSON(w, map[string]any{"results": res, "errors": errs, "hidden": hidden, "safeSearch": !unsafe, "adult": s.m.adultOn()})
	}))
	mux.HandleFunc("POST /api/adult", s.guard(func(w http.ResponseWriter, r *http.Request) {
		on := r.URL.Query().Get("on") == "1"
		s.m.SetAdult(on)
		writeJSON(w, map[string]bool{"ok": true, "adult": on})
	}))
	mux.HandleFunc("POST /api/private", s.guard(func(w http.ResponseWriter, r *http.Request) {
		on := r.URL.Query().Get("on") == "1"
		s.m.SetPrivate(on)
		writeJSON(w, map[string]bool{"ok": true, "private": on})
	}))
	mux.HandleFunc("POST /api/history/clear", s.guard(func(w http.ResponseWriter, r *http.Request) {
		s.m.ClearHistory()
		writeJSON(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/safe-search", s.guard(func(w http.ResponseWriter, r *http.Request) {
		on := r.URL.Query().Get("on") != "0"
		s.m.SetSafeSearch(on)
		writeJSON(w, map[string]bool{"safeSearch": on})
	}))
	mux.HandleFunc("GET /api/watch", s.guard(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"watches": s.m.Watches()})
	}))
	mux.HandleFunc("POST /api/watch", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query    string `json:"query"`
			Type     string `json:"type"`
			EveryMin int    `json:"everyMin"`
			Auto     bool   `json:"auto"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
			fail(w, err, 400)
			return
		}
		wt, err := s.m.AddWatch(req.Query, req.Type, req.EveryMin, req.Auto)
		if err != nil {
			fail(w, err, 400)
			return
		}
		writeJSON(w, wt)
	}))
	mux.HandleFunc("POST /api/watch/remove", s.guard(func(w http.ResponseWriter, r *http.Request) {
		if err := s.m.RemoveWatch(r.URL.Query().Get("id")); err != nil {
			fail(w, err, 404)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/watch/run", s.guard(func(w http.ResponseWriter, r *http.Request) {
		if err := s.m.RunWatchNow(r.URL.Query().Get("id")); err != nil {
			fail(w, err, 404)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	// open / reveal a file or folder on disk (paths are derived server-side, never from the client)
	mux.HandleFunc("POST /api/open", s.guard(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		idx := -1
		if v := q.Get("idx"); v != "" {
			idx, _ = strconv.Atoi(v)
		}
		p, err := s.m.FilePath(q.Get("hash"), idx)
		if err != nil {
			fail(w, err, 400)
			return
		}
		if _, err := os.Stat(p); err != nil {
			if _, err2 := os.Stat(p + ".part"); err2 != nil {
				fail(w, fmt.Errorf("not on disk yet"), 404)
				return
			}
			p = filepath.Dir(p)
		}
		if err := openPath(p, q.Get("reveal") == "1"); err != nil {
			fail(w, err, 500)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/pick-folder", s.guard(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"path": pickFolder(s.m.Settings().DownloadDir)})
	}))
	mux.HandleFunc("POST /api/system", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Action string
			Value  bool
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req)
		var err error
		switch req.Action {
		case "register":
			err = registerAssoc()
		case "autostart":
			err = setAutostart(req.Value)
		case "show":
			s.show()
		case "quit":
			writeJSON(w, map[string]bool{"ok": true})
			go func() { time.Sleep(200 * time.Millisecond); s.quit() }()
			return
		}
		if err != nil {
			fail(w, err, 500)
			return
		}
		writeJSON(w, map[string]bool{"ok": true, "autostart": autostartEnabled()})
	}))
	mux.HandleFunc("GET /api/system", s.guard(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"autostart": autostartEnabled()})
	}))
	// play a torrent's video in VLC (waits for the file list, then starts VLC on the stream URL)
	mux.HandleFunc("POST /api/vlc", s.guard(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		vlc := findVLC()
		if vlc == "" {
			fail(w, fmt.Errorf("VLC isn't installed — use Copy stream URL, or install VLC from videolan.org"), 404)
			return
		}
		idx := -1
		if v := q.Get("idx"); v != "" {
			idx, _ = strconv.Atoi(v)
		} else {
			var err error
			if idx, err = s.m.PickMedia(q.Get("hash"), 90*time.Second); err != nil {
				fail(w, err, 404)
				return
			}
		}
		rd, _, err := s.m.StreamFile(q.Get("hash"), idx) // validates the file and prioritises its start
		if err != nil {
			fail(w, err, 400)
			return
		}
		_ = rd.Close()
		u := fmt.Sprintf("http://127.0.0.1:%d/stream/%s/%d?t=%s", s.port, q.Get("hash"), idx, s.token)
		if err := launchVLC(vlc, u); err != nil {
			fail(w, err, 500)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	// play in SwiftTorr's own player window (libvlc); falls back to an installed VLC if the
	// bundled player files are missing.
	mux.HandleFunc("POST /api/player", s.guard(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		hash := q.Get("hash")
		idx := -1
		if v := q.Get("idx"); v != "" {
			idx, _ = strconv.Atoi(v)
		} else {
			var err error
			if idx, err = s.m.PickMedia(hash, 90*time.Second); err != nil {
				fail(w, err, 404)
				return
			}
		}
		rd, f, err := s.m.StreamFile(hash, idx) // validates the file and prioritises its start
		if err != nil {
			fail(w, err, 400)
			return
		}
		_ = rd.Close()
		u := fmt.Sprintf("http://127.0.0.1:%d/stream/%s/%d?t=%s", s.port, hash, idx, s.token)
		title := strings.TrimSuffix(filepath.Base(f.DisplayPath()), filepath.Ext(f.DisplayPath()))
		health := func(frac float64) (float64, int64, int64, bool, int64) { return s.m.StreamHealth(hash, idx, frac) }
		var startMs int64
		if q.Get("restart") != "1" {
			startMs = s.m.ResumeAt(hash)
		}
		pos := func(posMs, lenMs int64) { s.m.RecordPlayback(hash, posMs, lenMs) }
		if err := playEmbedded(playJob{url: u, title: title, health: health, startMs: startMs, onPos: pos}); err != nil {
			log.Printf("player: %v", err)
			if vlc := findVLC(); vlc != "" && launchVLC(vlc, u) == nil {
				writeJSON(w, map[string]any{"ok": true, "embedded": false})
				return
			}
			fail(w, err, 500)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "embedded": true, "resumeMs": startMs})
	}))
	// the user's own library: titles saved to stream later, and Continue watching
	mux.HandleFunc("GET /api/library", s.guard(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"library": s.m.Library()})
	}))
	mux.HandleFunc("POST /api/library", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var e LibEntry
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&e); err != nil {
			fail(w, err, 400)
			return
		}
		out, err := s.m.SaveToLibrary(e)
		if err != nil {
			fail(w, err, 400)
			return
		}
		writeJSON(w, out)
	}))
	mux.HandleFunc("POST /api/library/remove", s.guard(func(w http.ResponseWriter, r *http.Request) {
		s.m.RemoveFromLibrary(r.URL.Query().Get("id"), r.URL.Query().Get("progress") == "1")
		writeJSON(w, map[string]bool{"ok": true})
	}))
	// ---- web videos (yt-dlp) ----
	mux.HandleFunc("POST /api/web/play", s.guard(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page := q.Get("page")
		if !strings.HasPrefix(page, "https://") {
			fail(w, errors.New("bad video page"), 400)
			return
		}
		if !s.m.adultOn() {
			fail(w, errAdultOff, 403)
			return
		}
		ytSelfUpdate()
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		st, err := resolveWeb(ctx, page)
		if err != nil {
			fail(w, err, 502)
			return
		}
		quality := q.Get("quality")
		if quality == "" {
			quality = s.m.webQuality()
		}
		title := q.Get("title")
		if title == "" {
			title = st.Title
		}
		job, height := s.webJob(st, quality, title)
		if err := playEmbedded(job); err != nil {
			fail(w, err, 500)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "height": height})
	}))
	// what Play would open for a page (diagnostics: the stream URL and the headers it needs)
	mux.HandleFunc("GET /api/web/resolve", s.guard(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		if !strings.HasPrefix(page, "https://") {
			fail(w, errors.New("bad video page"), 400)
			return
		}
		if !s.m.adultOn() {
			fail(w, errAdultOff, 403)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		st, err := resolveWeb(ctx, page)
		if err != nil {
			fail(w, err, 502)
			return
		}
		quality := r.URL.Query().Get("quality")
		if quality == "" {
			quality = s.m.webQuality()
		}
		all := st.Quals
		st = st.pick(quality)
		play := st.URL
		if !isHLS(st.URL) {
			play = fmt.Sprintf("http://127.0.0.1:%d%s?t=%s", s.port, relayFor(st), s.token)
		}
		writeJSON(w, map[string]any{"url": st.URL, "play": play, "height": st.Height, "headers": st.Headers, "cookies": st.Cookies != "", "qualities": all})
	}))
	// ---- the download folder: what is in it, and Play / Open / Show / Rename / Recycle ----
	mux.HandleFunc("GET /api/folder", s.guard(func(w http.ResponseWriter, r *http.Request) {
		dir := s.m.DownloadDir()
		busy, webBusy := s.folderBusy()
		es, err := listFolder(dir, busy, webBusy)
		if err != nil {
			es = []FolderEntry{}
		}
		writeJSON(w, map[string]any{"dir": dir, "free": freeDisk(dir), "entries": es})
	}))
	mux.HandleFunc("POST /api/folder/action", s.guard(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		dir := s.m.DownloadDir()
		if q.Get("action") == "explore" { // the folder itself
			_ = os.MkdirAll(dir, 0o755)
			if err := openPath(dir, false); err != nil {
				fail(w, err, 500)
				return
			}
			writeJSON(w, map[string]bool{"ok": true})
			return
		}
		name := q.Get("name")
		p, err := folderChild(dir, name)
		if err != nil {
			fail(w, err, 400)
			return
		}
		busy, webBusy := s.folderBusy()
		inUse := busy[name] || (webBusy && partialExt[strings.ToLower(filepath.Ext(name))])
		switch q.Get("action") {
		case "open":
			err = openPath(p, false)
		case "reveal":
			err = openPath(p, true)
		case "play":
			var v string
			if v, err = bestVideo(p); err == nil {
				title := strings.TrimSuffix(filepath.Base(v), filepath.Ext(v))
				err = playEmbedded(playJob{url: fileURL(v), title: title})
			}
		case "rename":
			if inUse {
				err = errors.New("in use by a download: pause or remove it first")
			} else {
				err = renameInFolder(dir, name, q.Get("to"))
			}
		case "recycle":
			if inUse {
				err = errors.New("in use by a download: pause or remove it first")
			} else {
				err = recyclePath(p)
			}
		default:
			err = errors.New("unknown action")
		}
		if err != nil {
			fail(w, err, 400)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	// the qualities a web video offers (for "Play in quality")
	mux.HandleFunc("GET /api/web/qualities", s.guard(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		if !strings.HasPrefix(page, "https://") {
			fail(w, errors.New("bad video page"), 400)
			return
		}
		if !s.m.adultOn() {
			fail(w, errAdultOff, 403)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		st, err := resolveWeb(ctx, page)
		if err != nil {
			fail(w, err, 502)
			return
		}
		qs := st.Quals
		if qs == nil {
			qs = []webQuality{}
		}
		writeJSON(w, map[string]any{"qualities": qs, "default": s.m.webQuality()})
	}))
	mux.HandleFunc("GET /webrelay/{key}", s.guard(serveRelay))
	mux.HandleFunc("HEAD /webrelay/{key}", s.guard(serveRelay))
	mux.HandleFunc("POST /api/web/download", s.guard(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page := q.Get("page")
		if !strings.HasPrefix(page, "https://") {
			fail(w, errors.New("bad video page"), 400)
			return
		}
		if !s.m.adultOn() {
			fail(w, errAdultOff, 403)
			return
		}
		ytSelfUpdate()
		quality := q.Get("quality")
		if quality == "" {
			quality = s.m.webQuality()
		}
		d, err := StartWebDownload(s.m.DownloadDir(), page, q.Get("title"), q.Get("source"), quality)
		if err != nil {
			fail(w, err, 500)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "id": d.ID})
	}))
	mux.HandleFunc("GET /api/web/downloads", s.guard(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"downloads": WebDownloads()})
	}))
	mux.HandleFunc("POST /api/web/downloads/action", s.guard(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("action") == "open" {
			for _, d := range WebDownloads() {
				if d.ID == q.Get("id") && d.Path != "" {
					_ = openPath(d.Path, true)
				}
			}
		} else {
			WebDownloadAction(q.Get("id"), q.Get("action"))
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/web/open", s.guard(func(w http.ResponseWriter, r *http.Request) {
		if page := r.URL.Query().Get("page"); strings.HasPrefix(page, "https://") {
			openPrivate(page) // Brave private window
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))
	// stream a file while it is downloading (browser <video>, VLC, mpv, Kodi...)
	mux.HandleFunc("GET /stream/{hash}/{idx}", s.guard(func(w http.ResponseWriter, r *http.Request) {
		idx, _ := strconv.Atoi(r.PathValue("idx"))
		if r.PathValue("idx") == "best" { // the main video of the torrent; waits for metadata
			var err error
			if idx, err = s.m.PickMedia(r.PathValue("hash"), 120*time.Second); err != nil {
				fail(w, err, 404)
				return
			}
		}
		peek, _ := strconv.Atoi(r.URL.Query().Get("peek"))
		peek = min(max(peek, 0), 2)
		rd, f, tor, err := s.m.streamFile(r.PathValue("hash"), idx, peek)
		if err != nil {
			fail(w, err, 404)
			return
		}
		defer rd.Close()
		stop := make(chan struct{})
		defer close(stop)
		go func(h string) {
			tk := time.NewTicker(10 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tk.C:
					s.m.TouchStream(h)
				}
			}
		}(r.PathValue("hash"))
		w.Header().Set("Content-Disposition", "inline; filename=\""+filepath.Base(f.DisplayPath())+"\"")
		// Set the type ourselves (no sniffing = no wait for data) and send the response headers
		// right away, so a player doesn't time out while the first pieces are still arriving.
		if ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(f.DisplayPath()))); ct != "" {
			w.Header().Set("Content-Type", ct)
		} else if ct := videoTypes[strings.ToLower(filepath.Ext(f.DisplayPath()))]; ct != "" {
			w.Header().Set("Content-Type", ct)
		} else {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		if peek > 0 { // a timeline-peek connection: none of the player machinery below
			var src io.ReadSeeker = rd
			if peek == 2 {
				h := r.PathValue("hash")
				g := newGateReader(r.Context(), rd, tor, f, func() bool { return s.m.storyboardRoom(h) })
				defer g.release()
				src = g
			}
			http.ServeContent(earlyFlush{w}, r, filepath.Base(f.DisplayPath()), time.Time{}, src)
			return
		}
		// keep the next ~15 s of video at top priority, following the player's position
		var sent atomic.Int64
		start := rangeStart(r.Header.Get("Range"))
		hash, fidx := r.PathValue("hash"), idx
		lr := &logReader{Reader: rd, hash: hash}
		var win hotWindow
		hotStop := make(chan struct{})
		defer func() { close(hotStop); s.m.StreamHotRelease(hash, &win) }()
		go func() {
			tk := time.NewTicker(700 * time.Millisecond)
			defer tk.Stop()
			for {
				s.m.StreamHot(hash, fidx, start+sent.Load(), lr.waiting(), &win)
				select {
				case <-hotStop:
					return
				case <-tk.C:
				}
			}
		}()
		http.ServeContent(earlyFlush{countingResponse{w, &sent}}, r, filepath.Base(f.DisplayPath()), time.Time{}, lr)
	}))
	return mux
}

var videoTypes = map[string]string{".mkv": "video/x-matroska", ".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm",
	".avi": "video/x-msvideo", ".mov": "video/quicktime", ".ts": "video/mp2t", ".wmv": "video/x-ms-wmv",
	".mp3": "audio/mpeg", ".flac": "audio/flac", ".m4a": "audio/mp4", ".ogg": "audio/ogg", ".wav": "audio/wav", ".opus": "audio/ogg"}

// logReader reports why a stream stopped, if the torrent reader failed (anything but a normal end).
type logReader struct {
	torrent.Reader
	hash  string
	reads int
	since atomic.Int64 // unix ns when the read in progress started (0: none)
}

// waiting is how long the player has been blocked in a read (0 when it isn't waiting on us:
// reading cached data, or paused).
func (l *logReader) waiting() time.Duration {
	if t := l.since.Load(); t != 0 {
		return time.Since(time.Unix(0, t))
	}
	return 0
}

func (l *logReader) Read(p []byte) (int, error) {
	t0 := time.Now()
	l.since.Store(t0.UnixNano())
	defer l.since.Store(0)
	n, err := l.Reader.Read(p)
	// The library fails reads with this error while the torrent's downloading is switched off
	// (paused, queued, or idle between players); if it comes straight back on, carry on rather
	// than end the player's stream. A torrent that stays off still ends it after a few seconds.
	for tries := 0; n == 0 && err != nil && strings.Contains(err.Error(), "downloading disabled") && tries < 40; tries++ {
		time.Sleep(75 * time.Millisecond)
		n, err = l.Reader.Read(p)
	}
	l.reads++
	if err != nil || (l.reads <= 3 && n == 0) {
		log.Printf("stream %s: read #%d returned n=%d err=%v after %s (want %d)", l.hash[:8], l.reads, n, err, time.Since(t0).Round(time.Millisecond), len(p))
	}
	return n, err
}

// rangeStart returns the first byte of a simple "bytes=N-M" Range header (0 if absent or odd).
func rangeStart(h string) int64 {
	h = strings.TrimPrefix(strings.TrimSpace(h), "bytes=")
	if i := strings.IndexAny(h, "-,"); i > 0 {
		if n, err := strconv.ParseInt(h[:i], 10, 64); err == nil && n >= 0 {
			return n
		}
	}
	return 0
}

// countingResponse counts body bytes written to the player.
type countingResponse struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (c countingResponse) Write(b []byte) (int, error) {
	n, err := c.ResponseWriter.Write(b)
	c.n.Add(int64(n))
	return n, err
}
func (c countingResponse) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// earlyFlush sends the response headers as soon as they are written (before any body data).
type earlyFlush struct{ http.ResponseWriter }

func (e earlyFlush) WriteHeader(code int) {
	e.ResponseWriter.WriteHeader(code)
	if f, ok := e.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (e earlyFlush) Unwrap() http.ResponseWriter { return e.ResponseWriter }

func (s *Server) Serve(ln net.Listener) error {
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	return srv.Serve(ln)
}
