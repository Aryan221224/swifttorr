package main

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Some video servers only serve a stream with the cookies the site set while its page loaded
// (and some redirect first). libvlc can't send cookies, so such progressive streams (MP4 and the
// like) are relayed through SwiftTorr's local server: it asks the video server with the site's
// headers and cookies, follows redirects, passes the player's Range (seeking) through and streams
// the answer back. HLS playlists are opened by the player directly.

var (
	relayMu sync.Mutex
	relays  = map[string]*webStream{}
)

// relayFor registers s and returns the local path that serves it.
func relayFor(s *webStream) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	k := hex.EncodeToString(b)
	relayMu.Lock()
	relays[k] = s
	relayMu.Unlock()
	return "/webrelay/" + k
}

func isHLS(u string) bool { return strings.Contains(strings.ToLower(u), ".m3u8") }

var relayClient = &http.Client{Timeout: 0, Transport: &http.Transport{
	Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 60 * time.Second,
	MaxIdleConnsPerHost: 8,
}}

// relayServe, when set, serves a stream in place of the plain relay below (Android: with loading
// ahead, see webcache_mobile.go); false: use the plain relay.
var relayServe func(http.ResponseWriter, *http.Request, *webStream) bool

func serveRelay(w http.ResponseWriter, r *http.Request) {
	relayMu.Lock()
	s := relays[r.PathValue("key")]
	relayMu.Unlock()
	if s == nil {
		http.Error(w, "unknown stream", 404)
		return
	}
	if relayServe != nil && relayServe(w, r, s) {
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, s.URL, nil)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	if s.Cookies != "" {
		req.Header.Set("Cookie", s.Cookies)
	}
	if rg := r.Header.Get("Range"); rg != "" {
		req.Header.Set("Range", rg)
	}
	resp, err := relayClient.Do(req)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if w.Header().Get("Accept-Ranges") == "" && resp.StatusCode == 206 {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method == "HEAD" {
		return
	}
	buf := make([]byte, 256<<10)
	_, _ = io.CopyBuffer(w, resp.Body, buf)
}

// cookieHeader lists the cookies a jar holds for u as a Cookie header value.
func cookieHeader(j http.CookieJar, u string) string {
	pu, err := url.Parse(u)
	if err != nil || j == nil {
		return ""
	}
	var parts []string
	for _, c := range j.Cookies(pu) {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

// ytCookies turns yt-dlp's "cookies" field (Set-Cookie style, attributes included) into a Cookie
// header value.
func ytCookies(s string) string {
	var parts []string
	for _, f := range strings.Split(s, ";") {
		f = strings.TrimSpace(f)
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(k) {
		case "domain", "path", "expires", "max-age", "samesite", "secure", "httponly", "comment", "version":
			continue
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

// jarClient is a page-fetching client that keeps the cookies the site sets.
func jarClient() (*http.Client, http.CookieJar) {
	j, _ := cookiejar.New(nil)
	c := *searchClient
	c.Timeout = 20 * time.Second
	c.Jar = j
	return &c, j
}
