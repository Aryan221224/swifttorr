package main

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed web/index.html
var indexHTML []byte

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
		_, _ = w.Write(indexHTML)
	})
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
		res, errs := Search(SearchOpts{Query: q, Type: r.URL.Query().Get("type"), More: r.URL.Query().Get("more") == "1"})
		if res == nil {
			res = []Result{}
		}
		writeJSON(w, map[string]any{"results": res, "errors": errs})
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
	// stream a file while it is downloading (browser <video>, VLC, mpv, Kodi...)
	mux.HandleFunc("GET /stream/{hash}/{idx}", s.guard(func(w http.ResponseWriter, r *http.Request) {
		idx, _ := strconv.Atoi(r.PathValue("idx"))
		rd, f, err := s.m.StreamFile(r.PathValue("hash"), idx)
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
		http.ServeContent(w, r, filepath.Base(f.DisplayPath()), time.Time{}, rd)
	}))
	return mux
}

func (s *Server) Serve(ln net.Listener) error {
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	return srv.Serve(ln)
}
