package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Playing and downloading web videos with yt-dlp (public domain, bundled next to SwiftTorr.exe).
// yt-dlp knows how each site serves its video; SwiftTorr asks it for the stream of a page and plays
// that in the built-in player, or lets it download the file into the download folder.

// ytFormat: the best single file with picture and sound (no merging, so no ffmpeg needed), up to 4K.
const ytFormat = "b[height<=2160]/b"

// ytScript and ytExec replace the bundled yt-dlp.exe where it runs another way (Android: the
// yt-dlp program with the app's own Python).
var (
	ytScript string
	ytExec   func(ctx context.Context, script string, args []string) (*exec.Cmd, error)
)

func ytdlpPath() string {
	if ytScript != "" {
		return ytScript
	}
	name := "yt-dlp"
	if os.PathSeparator == '\\' {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		if p := filepath.Join(filepath.Dir(exe), name); fileExists(p) {
			return p
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

func fileExists(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() }

var errNoYtdlp = errors.New("yt-dlp.exe is missing: put it next to SwiftTorr.exe (it ships in the release zip)")

func ytCmd(ctx context.Context, args ...string) (*exec.Cmd, error) {
	p := ytdlpPath()
	if p == "" {
		return nil, errNoYtdlp
	}
	args = append([]string{"--no-warnings", "--no-playlist", "--socket-timeout", "30"}, args...)
	if ytExec != nil {
		return ytExec(ctx, p, args)
	}
	c := exec.CommandContext(ctx, p, args...)
	hideCmd(c)
	return c, nil
}

// webStream is what the player needs for a web video.
type webStream struct {
	URL     string
	Headers map[string]string
	Cookies string // Cookie header the video server wants (set by the site while its page loaded)
	Title   string
	Height  int
	Dur     float64
	Direct  bool         // found by SwiftTorr (not yt-dlp on the page itself): downloads save this URL
	Quals   []webQuality // the qualities on offer (see webquality.go)
	at      time.Time
}

var (
	streamMu    sync.Mutex
	streamCache = map[string]*webStream{} // page -> stream, reused for 20 min (stream links expire)
	ytUpdOnce   sync.Once
)

// ytSelfUpdate keeps yt-dlp current (sites change often), at most once per run, in the background.
func ytSelfUpdate() {
	ytUpdOnce.Do(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if c, err := ytCmd(ctx, "-U"); err == nil {
				if out, err := c.CombinedOutput(); err != nil {
					log.Printf("yt-dlp update: %v %s", err, strings.TrimSpace(string(out)))
				}
			}
		}()
	})
}

// resolveWeb finds the stream of a video page: with yt-dlp, and by reading the page itself when
// yt-dlp can't (see webfallback.go). Results are reused for 20 minutes.
func resolveWeb(ctx context.Context, page string) (*webStream, error) {
	streamMu.Lock()
	if s := streamCache[page]; s != nil && time.Since(s.at) < 20*time.Minute {
		streamMu.Unlock()
		return s, nil
	}
	streamMu.Unlock()
	resolvers := []func(context.Context, string) (*webStream, error){resolveYtdlp,
		func(ctx context.Context, p string) (*webStream, error) { return resolveFromPage(ctx, p, "", 0) }}
	if webFallbackFirst.MatchString(page) {
		resolvers[0], resolvers[1] = resolvers[1], resolvers[0]
	}
	var s *webStream
	var firstErr error
	for _, resolve := range resolvers {
		st, err := resolve(ctx, page)
		if err == nil {
			// video servers often refuse requests that don't come from the site's own page
			if st.Headers == nil {
				st.Headers = map[string]string{}
			}
			if st.Headers["Referer"] == "" && st.Headers["referer"] == "" {
				st.Headers["Referer"] = page
			}
			if st.Headers["User-Agent"] == "" && st.Headers["user-agent"] == "" {
				st.Headers["User-Agent"] = browserUA
			}
			err = checkStream(ctx, page, st)
		}
		if err == nil {
			s = st
			break
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if s == nil {
		return nil, firstErr
	}
	streamMu.Lock()
	streamCache[page] = s
	streamMu.Unlock()
	return s, nil
}

// errOpenInBrowser: the site gives no stream SwiftTorr can play for this page.
var errOpenInBrowser = errors.New("this site doesn't give SwiftTorr a playable video for this page: open it in your browser instead")

var probeClient = &http.Client{Timeout: 15 * time.Second}

// probeStream asks for the first bytes of s as the player would.
func probeStream(ctx context.Context, s *webStream) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
	if err != nil {
		return 0, "", err
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	if s.Cookies != "" {
		req.Header.Set("Cookie", s.Cookies)
	}
	if !isHLS(s.URL) {
		req.Header.Set("Range", "bytes=0-0")
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(resp.Body, head)
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.HasPrefix(strings.TrimSpace(string(head[:n])), "#EXTM3U") {
		ct = "application/vnd.apple.mpegurl"
	}
	return resp.StatusCode, ct, nil
}

// checkStream makes sure s is a video the player can open. A server that refuses the page as
// Referer gets the address of the player the page embeds from that server, which is where a
// browser playing the video asks from. A web page instead of a video means the site can't be
// played here.
func checkStream(ctx context.Context, page string, s *webStream) error {
	code, ct, err := probeStream(ctx, s)
	if err != nil {
		return nil // slow or busy server: let the player try (it retries and reports)
	}
	if code == 403 || code == 401 {
		if emb := embedOnHost(ctx, page, s.URL); emb != "" && emb != s.Headers["Referer"] {
			prev := s.Headers["Referer"]
			delete(s.Headers, "referer")
			s.Headers["Referer"] = emb
			if code, ct, err = probeStream(ctx, s); err != nil {
				code = 200
			}
			if code < 400 {
				s.Direct = true // downloads must send this Referer too
			} else {
				s.Headers["Referer"] = prev
			}
		}
	}
	switch {
	case code == 401 || code == 403 || code == 404 || code == 410:
		return fmt.Errorf("the video server refused the stream (HTTP %d): open the page in your browser instead", code)
	case code >= 500:
		return nil // a busy server (502, 503...) is usually a one-off: the player retries
	case strings.HasPrefix(ct, "text/html"):
		return errOpenInBrowser
	}
	return nil
}

var reEmbedURL = regexp.MustCompile(`"embedUrl"\s*:\s*"((?:[^"\\]|\\.)+)"`)

// embedOnHost finds the player page embeds from the host that serves stream.
func embedOnHost(ctx context.Context, page, stream string) string {
	if sameSite(page, stream) {
		return ""
	}
	body, err := getPageWithHeaders(ctx, pageClient(ctx), page, map[string]string{"Referer": page})
	if err != nil {
		return ""
	}
	var found []string
	for _, m := range reIframe.FindAllStringSubmatch(body, -1) {
		found = append(found, html.UnescapeString(m[1]))
	}
	for _, m := range reEmbedURL.FindAllStringSubmatch(body, -1) {
		found = append(found, unescJS(m[1]))
	}
	for _, f := range found {
		if f = absURL(page, f); strings.HasPrefix(f, "http") && sameSite(f, stream) {
			return f
		}
	}
	return ""
}

// resolveYtdlp asks yt-dlp for the stream of a video page.
func resolveYtdlp(ctx context.Context, page string) (*webStream, error) {
	c, err := ytCmd(ctx, "-J", "-f", ytFormat, page)
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndex(msg, "ERROR: "); i >= 0 {
			msg = msg[i+7:]
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("can't open this video: %s", cleanYtErr(firstLine(msg)))
	}
	return parseYtInfo(out)
}

var reYtPrefix = regexp.MustCompile(`^\[[^\]]+\]\s*[^:\s]+:\s*`)

// cleanYtErr turns a yt-dlp error into a short message for the app.
func cleanYtErr(msg string) string {
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "private video"):
		return "this video is private"
	case strings.HasPrefix(low, "unsupported url"):
		return "SwiftTorr can't read this site's player"
	}
	msg = reYtPrefix.ReplaceAllString(msg, "")
	if i := strings.Index(msg, " Use --cookies"); i > 0 {
		msg = msg[:i]
	}
	return strings.TrimSpace(msg)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// vlcOptions turns the headers a site expects into libvlc media options.
func (s *webStream) vlcOptions() []string {
	var o []string
	for k, v := range s.Headers {
		switch strings.ToLower(k) {
		case "user-agent":
			o = append(o, ":http-user-agent="+v)
		case "referer":
			o = append(o, ":http-referrer="+v)
		}
	}
	if !hasPrefix(o, ":http-referrer=") {
		if u := s.Headers["Origin"]; u != "" {
			o = append(o, ":http-referrer="+u)
		}
	}
	return o
}

func hasPrefix(list []string, p string) bool {
	for _, x := range list {
		if strings.HasPrefix(x, p) {
			return true
		}
	}
	return false
}

// ---- downloads ----

// WebDownload is one video being saved by yt-dlp.
type WebDownload struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Page     string  `json:"page"`
	Source   string  `json:"source"`
	Progress float64 `json:"progress"` // 0..1
	Speed    string  `json:"speed"`
	ETA      string  `json:"eta"`
	State    string  `json:"state"` // downloading, done, failed, cancelled
	Error    string  `json:"error,omitempty"`
	Path     string  `json:"path,omitempty"`
	Added    int64   `json:"added"`
	cancel   context.CancelFunc
	quality  string // "auto" or a height (see webquality.go)
}

var (
	wdMu   sync.Mutex
	wdList []*WebDownload
	wdSeq  int
	reProg = regexp.MustCompile(`^SWT\|\s*([\d.]+)%\|([^|]*)\|([^|]*)$`)
)

var reNetErr = regexp.MustCompile(`(?i)timed? ?out|timeout|reset by peer|connection (aborted|refused|broken)|No address associated|unreachable|EOF|temporar|handshake|HTTP 5\d\d|broken pipe`)

// StartWebDownload saves a web video into dir with yt-dlp.
func StartWebDownload(dir, page, title, source, quality string) (*WebDownload, error) {
	if ytdlpPath() == "" {
		return nil, errNoYtdlp
	}
	wdMu.Lock()
	for _, d := range wdList {
		if d.Page == page && d.State == "downloading" {
			wdMu.Unlock()
			return d, nil
		}
	}
	wdSeq++
	ctx, cancel := context.WithCancel(context.Background())
	d := &WebDownload{ID: strconv.Itoa(wdSeq), Title: title, Page: page, Source: source, State: "downloading", Added: time.Now().Unix(), cancel: cancel, quality: quality}
	wdList = append([]*WebDownload{d}, wdList...)
	wdMu.Unlock()
	go func() {
		defer cancel()
		err := runWebDownload(ctx, d, dir)
		for n := 1; mobileBuild && n <= 4 && err != nil && ctx.Err() == nil && reNetErr.MatchString(err.Error()); n++ {
			// a phone's connection comes and goes: try again, what is there is kept
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(n*n) * 2 * time.Second):
				err = runWebDownload(ctx, d, dir)
			}
		}
		wdMu.Lock()
		defer wdMu.Unlock()
		switch {
		case d.State == "waiting": // stopped until Wi-Fi is back (phones): started again then
		case ctx.Err() != nil:
			d.State = "cancelled"
		case err != nil:
			d.State, d.Error = "failed", err.Error()
		default:
			d.State, d.Progress = "done", 1
			if privateMode.Load() {
				toast("Download finished", "A video finished downloading")
			} else {
				toast("Download finished", d.Title)
			}
		}
	}()
	return d, nil
}

// webFast, when set (Android), saves a video that is one plain file over several connections.
var webFast func(ctx context.Context, d *WebDownload, s *webStream, path string) (bool, error)

func runWebDownload(ctx context.Context, d *WebDownload, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	out := filepath.Join(dir, "%(title).150B [%(extractor)s %(id)s].%(ext)s")
	target := d.Page
	var extra []string
	s, err := resolveWeb(ctx, d.Page)
	if err != nil && webFallbackFirst.MatchString(d.Page) {
		return err
	}
	if err == nil && !s.Direct && webFast != nil {
		// the stream is known already: no need to have yt-dlp read the page a second time
		q := d.quality
		if q == "" || q == "auto" {
			q = "9999"
		}
		if one := s.pick(q); !isHLS(one.URL) && strings.HasPrefix(one.URL, "http") && !strings.Contains(one.URL, ".mpd") {
			name := safeFileName(d.Title)
			if name == "" {
				name = "video"
			}
			if ok, err := webFast(ctx, d, one, filepath.Join(dir, name+" ["+safeFileName(d.Source)+"].mp4")); ok {
				return err
			}
		}
	}
	if err == nil && s.Direct {
		// SwiftTorr found the stream itself (a site yt-dlp can't read, an embedded player, or a
		// server that wants its player's address as Referer): save that, with the same headers
		q := d.quality
		if autoHeight != nil && (q == "" || q == "auto") {
			q = "9999" // Auto follows the connection for watching; a download takes the best
			for _, x := range s.Quals {
				if x.Auto {
					q = "auto"
				}
			}
		}
		s = s.pick(q)
		if !isHLS(s.URL) {
			// a plain file: SwiftTorr saves it itself (its link may end in .php or the like,
			// which yt-dlp won't save under)
			name := safeFileName(d.Title)
			if name == "" {
				name = "video"
			}
			to := filepath.Join(dir, name+" ["+safeFileName(d.Source)+"].mp4")
			if webFast != nil {
				if ok, err := webFast(ctx, d, s, to); ok {
					return err
				}
			}
			return directDownload(ctx, d, s, to)
		}
		target = s.URL
		for k, v := range s.Headers {
			extra = append(extra, "--add-header", k+":"+v)
		}
		if s.Cookies != "" {
			extra = append(extra, "--add-header", "Cookie:"+s.Cookies)
		}
		name := safeFileName(d.Title)
		if name == "" {
			name = "video"
		}
		out = filepath.Join(dir, name+" ["+safeFileName(d.Source)+"].%(ext)s")
	}
	args := append([]string{"-f", "b/bv*", "--newline", "--no-mtime",
		"--progress-template", "download:SWT|%(progress._percent_str)s|%(progress._speed_str)s|%(progress._eta_str)s",
		"--print", "after_move:SWTPATH|%(filepath)s", "-o", out}, extra...)
	if target == d.Page {
		args[1] = ytFormatFor(d.quality)
	}
	if mobileBuild { // phone networks: several pieces at once where the site sends pieces
		args = append(args, "-N", "4", "--retries", "15", "--fragment-retries", "15")
	}
	c, err := ytCmd(ctx, append(args, target)...)
	if err != nil {
		return err
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr strings.Builder
	c.Stderr = &stderr
	if err := c.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		if m := reProg.FindStringSubmatch(ln); m != nil {
			p, _ := strconv.ParseFloat(m[1], 64)
			wdMu.Lock()
			d.Progress, d.Speed, d.ETA = p/100, strings.TrimSpace(m[2]), strings.TrimSpace(m[3])
			wdMu.Unlock()
		} else if strings.HasPrefix(ln, "SWTPATH|") {
			wdMu.Lock()
			d.Path = strings.TrimPrefix(ln, "SWTPATH|")
			wdMu.Unlock()
		}
	}
	if err := c.Wait(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndex(msg, "ERROR: "); i >= 0 {
			msg = msg[i+7:]
		}
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(firstLine(msg))
	}
	return nil
}

// WebDownloads lists the web downloads (newest first).
func WebDownloads() []WebDownload {
	wdMu.Lock()
	defer wdMu.Unlock()
	out := make([]WebDownload, len(wdList))
	for i, d := range wdList {
		out[i] = *d
		out[i].cancel = nil
	}
	return out
}

// WebDownloadAction cancels a running download or removes a finished one from the list.
func WebDownloadAction(id, action string) {
	wdMu.Lock()
	defer wdMu.Unlock()
	for i, d := range wdList {
		if d.ID != id {
			continue
		}
		switch action {
		case "cancel":
			if d.cancel != nil {
				d.cancel()
			}
		case "remove":
			if d.State != "downloading" {
				wdList = append(wdList[:i], wdList[i+1:]...)
			}
		}
		return
	}
}

var reBadName = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)

// safeFileName makes a title usable as a Windows file name.
func safeFileName(s string) string {
	s = strings.TrimSpace(reBadName.ReplaceAllString(s, " "))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 150 {
		s = s[:150]
	}
	return strings.TrimRight(s, ". ")
}
