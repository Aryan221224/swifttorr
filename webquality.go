package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Web video qualities. A site often offers its video in several sizes (separate MP4 files, HLS
// variants) and an adaptive HLS playlist that carries them all. Each resolve keeps that list;
// Play and Download take a quality: "auto" (the adaptive playlist, so the player follows the
// connection, else the best file) or a height such as "1080" (that size, else the nearest below).

type webQuality struct {
	Label   string            `json:"label"`
	Height  int               `json:"height"`
	Auto    bool              `json:"auto"` // the adaptive playlist (all qualities)
	URL     string            `json:"-"`
	Headers map[string]string `json:"-"`
	Cookies string            `json:"-"`
}

func qualityLabel(h int) string {
	switch {
	case h >= 2160:
		return "4K"
	case h > 0:
		return strconv.Itoa(h) + "p"
	}
	return "Original"
}

// addQuality keeps one entry per height (the first offered wins) and one Auto entry.
func addQuality(qs []webQuality, q webQuality) []webQuality {
	for _, x := range qs {
		if x.Auto == q.Auto && (q.Auto || x.Height == q.Height) {
			return qs
		}
	}
	if q.Auto {
		q.Label = "Auto"
	} else {
		q.Label = qualityLabel(q.Height)
	}
	return append(qs, q)
}

// sortQualities: Auto first, then the biggest picture first.
func sortQualities(qs []webQuality) {
	sort.SliceStable(qs, func(i, j int) bool {
		if qs[i].Auto != qs[j].Auto {
			return qs[i].Auto
		}
		return qs[i].Height > qs[j].Height
	})
}

// autoHeight, when set, chooses the size for Auto when there is no adaptive playlist (Android:
// what the connection carries); webHealth reports the loading of a relayed stream to the player.
var (
	autoHeight func(*webStream, []webQuality) int
	webHealth  func(*webStream) streamHealth
)

// pick returns the stream to play for quality q ("auto", "" or a height).
func (s *webStream) pick(q string) *webStream {
	if len(s.Quals) == 0 {
		return s
	}
	var chosen *webQuality
	want, _ := strconv.Atoi(q)
	if want <= 0 { // auto: the adaptive playlist, else the biggest file
		for i := range s.Quals {
			if s.Quals[i].Auto {
				chosen = &s.Quals[i]
				break
			}
		}
		if chosen == nil && autoHeight != nil && len(s.Quals) > 1 {
			return s.pick(strconv.Itoa(max(autoHeight(s, s.Quals), 1)))
		}
		if chosen == nil {
			for i := range s.Quals {
				if chosen == nil || s.Quals[i].Height > chosen.Height {
					chosen = &s.Quals[i]
				}
			}
		}
	} else { // that height, else the nearest below, else the smallest there is
		for i := range s.Quals {
			x := &s.Quals[i]
			if x.Auto || x.Height > want {
				continue
			}
			if chosen == nil || x.Height > chosen.Height {
				chosen = x
			}
		}
		if chosen == nil {
			for i := range s.Quals {
				x := &s.Quals[i]
				if !x.Auto && (chosen == nil || x.Height < chosen.Height) {
					chosen = x
				}
			}
		}
	}
	if chosen == nil || chosen.URL == "" {
		return s
	}
	c := *s
	c.URL, c.Height = chosen.URL, chosen.Height
	if chosen.Headers != nil { // the stream's own headers win (checkStream may have fixed its Referer)
		h := map[string]string{}
		for k, v := range chosen.Headers {
			h[k] = v
		}
		for k, v := range s.Headers {
			if strings.EqualFold(k, "referer") {
				delete(h, "referer")
			}
			h[k] = v
		}
		c.Headers = h
	}
	if chosen.Cookies != "" {
		c.Cookies = chosen.Cookies
	}
	return &c
}

// parseYtInfo reads yt-dlp's JSON for a page: the stream it picked and every quality on offer.
func parseYtInfo(out []byte) (*webStream, error) {
	var info struct {
		URL      string            `json:"url"`
		Headers  map[string]string `json:"http_headers"`
		Title    string            `json:"title"`
		Height   int               `json:"height"`
		Duration float64           `json:"duration"`
		Cookies  string            `json:"cookies"`
		Formats  []struct {
			FormatID string            `json:"format_id"`
			URL      string            `json:"url"`
			Manifest string            `json:"manifest_url"`
			Protocol string            `json:"protocol"`
			Headers  map[string]string `json:"http_headers"`
			Height   int               `json:"height"`
			Cookies  string            `json:"cookies"`
			Vcodec   string            `json:"vcodec"`
			Acodec   string            `json:"acodec"`
		} `json:"formats"`
		FormatID string `json:"format_id"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return nil, fmt.Errorf("can't open this video: %v", err)
	}
	s := &webStream{URL: info.URL, Headers: info.Headers, Title: info.Title, Height: info.Height, Dur: info.Duration, Cookies: ytCookies(info.Cookies), at: time.Now()}
	if s.URL == "" { // pick the chosen format from the list
		for _, f := range info.Formats {
			if f.FormatID == info.FormatID {
				s.URL, s.Headers, s.Height, s.Cookies = f.URL, f.Headers, f.Height, ytCookies(f.Cookies)
			}
		}
	}
	// Sites that stream adaptive HLS often keep their higher qualities as video-only variants with
	// a separate audio track, which a single "best file" can't include. The player handles the
	// whole HLS playlist itself (switching qualities as the line allows), so when one offers a
	// higher picture than the single file, play the playlist instead.
	best := s.Height
	var master *webQuality
	for _, f := range info.Formats {
		hls := strings.HasPrefix(f.Protocol, "m3u8")
		if hls && f.Manifest != "" && f.Height <= 2160 {
			if master == nil || f.Height > master.Height {
				master = &webQuality{Auto: true, Height: f.Height, URL: f.Manifest, Headers: f.Headers, Cookies: ytCookies(f.Cookies)}
			}
			if f.Height > best {
				best = f.Height
				s.URL, s.Height = f.Manifest, f.Height
				if f.Headers != nil {
					s.Headers = f.Headers
				}
			}
		}
	}
	// the qualities a viewer can choose: files with picture and sound (MP4 first), then HLS
	// variants that carry their own sound
	if master != nil {
		s.Quals = addQuality(s.Quals, *master)
	}
	for _, pass := range []bool{false, true} {
		for _, f := range info.Formats {
			hls := strings.HasPrefix(f.Protocol, "m3u8")
			if hls != pass || f.URL == "" || f.Height <= 0 || f.Height > 2160 || f.Vcodec == "none" || f.Acodec == "none" ||
				strings.Contains(f.Protocol, "dash") {
				continue
			}
			s.Quals = addQuality(s.Quals, webQuality{Height: f.Height, URL: f.URL, Headers: f.Headers, Cookies: ytCookies(f.Cookies)})
		}
	}
	sortQualities(s.Quals)
	if s.URL == "" {
		return nil, errors.New("can't open this video: no playable stream")
	}
	return s, nil
}

// pageQualities turns the streams a page offers into choosable qualities.
func pageQualities(cs []candidate, cookies func(string) string) []webQuality {
	var qs []webQuality
	for _, c := range cs {
		if c.hls && c.height == 0 {
			qs = addQuality(qs, webQuality{Auto: true, URL: c.url, Cookies: cookies(c.url)})
		} else if c.height > 0 {
			qs = addQuality(qs, webQuality{Height: c.height, URL: c.url, Cookies: cookies(c.url)})
		}
	}
	sortQualities(qs)
	return qs
}

// ytFormatFor is yt-dlp's format choice for a download in quality q.
func ytFormatFor(q string) string {
	if h, _ := strconv.Atoi(q); h > 0 {
		return fmt.Sprintf("b[height<=%d]/b", h)
	}
	return ytFormat
}
