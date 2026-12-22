//go:build android || mobile

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Thumbnails of web videos come through the app rather than straight from dozens of picture
// servers to the page: with remembered name lookups, the site's own page as referrer (some servers
// want it), a second try, and a few at a time so they don't crowd out the search itself. They are
// kept in memory only, at most imgMax bytes.

const imgMax = 20 << 20

type img struct {
	b   []byte
	typ string
}

var (
	imgMu    sync.Mutex
	imgCache = map[string]img{}
	imgOrder []string
	imgSize  int
	imgRoom  = make(chan struct{}, 10)
	imgGone  = map[string]bool{} // pictures that don't exist: asking again won't help
)

func fetchImage(ctx context.Context, u, page string) (img, error) {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "https" && p.Scheme != "http") || p.Hostname() == "" || net.ParseIP(p.Hostname()) != nil ||
		!strings.Contains(p.Hostname(), ".") || strings.HasSuffix(p.Hostname(), ".local") {
		return img{}, errors.New("not a picture address")
	}
	imgMu.Lock()
	if x, ok := imgCache[u]; ok {
		imgMu.Unlock()
		return x, nil
	}
	gone := imgGone[u]
	imgMu.Unlock()
	if gone {
		return img{}, errGone
	}
	if dnsDown() && !dnsKnown(p.Hostname()) { // the page asks again when names are found again
		return img{}, errNoLookup
	}
	select {
	case imgRoom <- struct{}{}:
		defer func() { <-imgRoom }()
	case <-ctx.Done():
		return img{}, ctx.Err()
	}
	for try := 0; ; try++ {
		x, again, err := getImage(ctx, u, page)
		if err == nil {
			imgMu.Lock()
			if _, ok := imgCache[u]; !ok {
				imgCache[u] = x
				imgOrder = append(imgOrder, u)
				imgSize += len(x.b)
				for imgSize > imgMax && len(imgOrder) > 1 {
					imgSize -= len(imgCache[imgOrder[0]].b)
					delete(imgCache, imgOrder[0])
					imgOrder = imgOrder[1:]
				}
			}
			imgMu.Unlock()
			return x, nil
		}
		if !again && ctx.Err() == nil {
			imgMu.Lock()
			if len(imgGone) > 5000 {
				clear(imgGone)
			}
			imgGone[u] = true
			imgMu.Unlock()
			return img{}, errGone
		}
		if try >= 2 || ctx.Err() != nil || dnsDown() {
			return img{}, err
		}
		select {
		case <-ctx.Done():
			return img{}, ctx.Err()
		case <-time.After(time.Duration(try+1) * 600 * time.Millisecond):
		}
	}
}

func getImage(ctx context.Context, u, page string) (img, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return img{}, false, err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "image/avif,image/webp,image/*,*/*;q=0.5")
	if strings.HasPrefix(page, "https://") {
		req.Header.Set("Referer", page)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return img{}, true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return img{}, resp.StatusCode >= 500 || resp.StatusCode == 429, httpErr(resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 3<<20))
	if err != nil {
		return img{}, true, err
	}
	typ := http.DetectContentType(b)
	if !strings.HasPrefix(typ, "image/") {
		if typ = resp.Header.Get("Content-Type"); typ != "image/avif" && typ != "image/heic" { // the sniffer knows neither
			return img{}, false, errors.New("not a picture")
		}
	}
	return img{b, typ}, false, nil
}

var errGone = errors.New("no such picture")

// onePixel tells the page that a picture doesn't exist, as opposed to an error, after which it tries again.
var onePixel = []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\x00\x00\x00!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")

func serveImage(w http.ResponseWriter, r *http.Request) {
	x, err := fetchImage(r.Context(), r.URL.Query().Get("u"), r.URL.Query().Get("p"))
	if errors.Is(err, errGone) {
		x, err = img{onePixel, "image/gif"}, nil
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", x.typ)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(x.b)
}
