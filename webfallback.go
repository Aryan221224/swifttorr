package main

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// When yt-dlp can't open a site (no support for it, or its support is out of date), SwiftTorr
// reads the stream from the video page itself, as the site's own player does: the player config
// (Aylo "mediaDefinitions", KVS "video_url"/"video_alt_url", <source> tags), the schema.org
// contentUrl, or plain media links. A same-site embed page is followed once; a player embedded
// from another host is handed to yt-dlp. The highest quality found is used.

// webFallbackFirst: sites where yt-dlp is known not to work; the page is read first for them.
var webFallbackFirst = regexp.MustCompile(`(?i)^https://(www\.)?(tube8\.[a-z]+|josporn\.net|mat6tube\.com|drtuber\.com|pornflip\.com|rule34video\.com|nuvid\.com|pussyspace\.com|hypnoporn\.net|noodlemagazine\.com|pornzog\.com)/`)

// reFileHost: paid file lockers. Their links end in .mp4 but serve a web page, never the video.
var reFileHost = regexp.MustCompile(`(?i)^https?://(www\.)?(k2s\.cc|keep2share\.[a-z]+|fboom\.me|fileboom\.me|tezfiles\.com|rapidgator\.net|rg\.to|nitroflare\.com|nitro\.download)/`)

// player config endpoint (DrTuber / Nuvid players): configUrl: '/player_config_json/', configData: {vid: N, ...}
var (
	reCfgURL = regexp.MustCompile(`configUrl\s*:\s*'(/player_config_json/)'`)
	reCfgVid = regexp.MustCompile(`(?s)configData\s*:\s*\{.{0,40}?vid\s*:\s*(\d+)`)
)

// sister front-ends of one video platform (same IDs, same videos): when one is too slow to answer,
// the other serves the page
var reNoodle = regexp.MustCompile(`^https://(?:www\.)?noodlemagazine\.com/watch/(-?\d+_\d+)`)

var (
	reAyloDefs   = regexp.MustCompile(`"format":"(hls|mp4)","videoUrl":"((?:[^"\\]|\\.)+)"`)
	reKVSURL     = regexp.MustCompile(`(video_url|video_alt_url\d*)\s*:\s*'([^']+)'`)
	reKVSText    = regexp.MustCompile(`(video_url|video_alt_url\d*)_text\s*:\s*'([^']*)'`)
	reSourceTag  = regexp.MustCompile(`<source[^>]+src="([^"]+)"[^>]*>`)
	reVideoSrc   = regexp.MustCompile(`<video[^>]+src="([^"]+)"`)
	reContentURL = regexp.MustCompile(`"contentUrl"\s*:\s*"((?:[^"\\]|\\.)+)"`)
	reMediaURL   = regexp.MustCompile(`https?:\\?/\\?/[^"'\s<>()]+?\.(?:mp4|m3u8)(?:[?/][^"'\s<>()]*)?`)
	reIframe     = regexp.MustCompile(`<iframe[^>]+src="([^"]+)"`)
	reHeight     = regexp.MustCompile(`(?i)(?:^|[^\d])(2160|1440|1080|720|480|360|240)p?(?:[^\d]|$)`)
	reNotMain    = regexp.MustCompile(`(?i)preview|trailer|/tmb/|thumb|screenshot|_tr\.|/tr_|teaser|promo|/ads?/|banner`)
)

type candidate struct {
	url    string
	height int
	hls    bool
}

func heightOf(s string) int {
	if m := reHeight.FindAllStringSubmatch(s, -1); m != nil {
		return atoi(m[len(m)-1][1])
	}
	return 0
}

func unescJS(s string) string {
	var out string
	if json.Unmarshal([]byte(`"`+s+`"`), &out) == nil {
		s = out
	}
	return html.UnescapeString(strings.ReplaceAll(s, `\/`, `/`))
}

func absURL(base, u string) string {
	if strings.HasPrefix(u, "//") {
		return "https:" + u
	}
	if b, err := url.Parse(base); err == nil {
		if r, err := b.Parse(u); err == nil {
			return r.String()
		}
	}
	return u
}

// pageCandidates lists the streams a video page offers, best first.
func pageCandidates(ctx context.Context, page, body string) []candidate {
	var cs []candidate
	add := func(u string, h int) {
		u = absURL(page, strings.TrimSpace(u))
		if u == "" || reNotMain.MatchString(u) || !strings.HasPrefix(u, "http") || strings.Contains(u, "#") || reFileHost.MatchString(u) {
			return
		}
		if p, err := url.Parse(u); err == nil && (strings.HasPrefix(p.Path, "/e/") || strings.HasPrefix(p.Path, "/embed")) {
			return // a player page whose address ends in .mp4 (streamtape.com/e/.../name.mp4), not a file
		}
		if h == 0 {
			h = heightOf(u)
		}
		cs = append(cs, candidate{url: u, height: h, hls: strings.Contains(strings.ToLower(u), ".m3u8")})
	}
	// Aylo sites (Tube8 and others): the player asks an endpoint for the list of qualities
	for _, m := range reAyloDefs.FindAllStringSubmatch(body, -1) {
		cs = append(cs, ayloQualities(ctx, page, unescJS(m[2]))...)
	}
	// DrTuber / Nuvid players: the files come from the player config endpoint
	if reCfgURL.MatchString(body) {
		if m := reCfgVid.FindStringSubmatch(body); m != nil {
			cs = append(cs, playerConfig(ctx, page, m[1])...)
		}
	}
	// KVS sites: video_url, video_alt_url, video_alt_url2... each with a quality label
	labels := map[string]string{}
	for _, m := range reKVSText.FindAllStringSubmatch(body, -1) {
		labels[m[1]] = m[2]
	}
	for _, m := range reKVSURL.FindAllStringSubmatch(body, -1) {
		if strings.HasPrefix(m[2], "function/") {
			continue // scrambled link (needs the site's script): skip
		}
		add(m[2], heightOf(labels[m[1]]+" "+m[2]))
	}
	for _, m := range reSourceTag.FindAllStringSubmatch(body, -1) {
		add(html.UnescapeString(m[1]), heightOf(m[0]))
	}
	for _, m := range reVideoSrc.FindAllStringSubmatch(body, -1) {
		if !strings.HasPrefix(m[1], "blob:") {
			add(html.UnescapeString(m[1]), 0)
		}
	}
	for _, m := range reContentURL.FindAllStringSubmatch(body, -1) {
		if u := unescJS(m[1]); strings.Contains(u, ".mp4") || strings.Contains(u, ".m3u8") || strings.Contains(u, "get_file") {
			add(u, 0)
		}
	}
	// plain media links in the page too (a labelled quality among them can beat the above)
	for _, u := range reMediaURL.FindAllString(body, -1) {
		add(unescJS(u), 0)
	}
	// best first: an HLS playlist (it carries every quality) or the highest MP4
	score := func(c candidate) int {
		s := c.height
		if c.hls && c.height == 0 {
			s = 1000 // a master playlist: all qualities
		}
		return s
	}
	for i := 1; i < len(cs); i++ {
		for j := i; j > 0 && score(cs[j]) > score(cs[j-1]); j-- {
			cs[j], cs[j-1] = cs[j-1], cs[j]
		}
	}
	return cs
}

// ayloQualities reads an Aylo media endpoint: a JSON list of qualities, or a playlist itself.
func ayloQualities(ctx context.Context, page, u string) []candidate {
	body, err := getPageWithHeaders(ctx, pageClient(ctx), u, map[string]string{"Referer": page})
	if err != nil {
		return nil
	}
	body = strings.TrimSpace(body)
	if strings.HasPrefix(body, "#EXTM3U") {
		return []candidate{{url: u, hls: true}}
	}
	var list []struct {
		Quality  any    `json:"quality"`
		VideoURL string `json:"videoUrl"`
		Format   string `json:"format"`
	}
	if json.Unmarshal([]byte(body), &list) != nil {
		return nil
	}
	var cs []candidate
	for _, q := range list {
		if q.VideoURL == "" {
			continue
		}
		h := 0
		switch v := q.Quality.(type) {
		case string:
			h, _ = strconv.Atoi(v)
		case float64:
			h = int(v)
		case []any:
			for _, x := range v {
				if f, ok := x.(float64); ok && int(f) > h {
					h = int(f)
				}
			}
		}
		cs = append(cs, candidate{url: q.VideoURL, height: h, hls: strings.Contains(q.VideoURL, ".m3u8") || q.Format == "hls"})
	}
	return cs
}

// playerConfig asks a DrTuber-style player's config endpoint for its files, the way the player's
// own script does (an XHR from the embed page).
func playerConfig(ctx context.Context, page, vid string) []candidate {
	cfg := absURL(page, "/player_config_json/?vid="+vid+"&aid=0&domain_id=0&embed=1&ref=null&check_speed=0")
	body, err := getPageWithHeaders(ctx, pageClient(ctx), cfg, map[string]string{"Referer": page,
		"X-Requested-With": "XMLHttpRequest", "Accept": "application/json, text/javascript, */*; q=0.01"})
	if err != nil {
		return nil
	}
	var v struct {
		Files map[string]any `json:"files"`
	}
	if json.Unmarshal([]byte(body), &v) != nil {
		return nil
	}
	heights := map[string]int{"4k": 2160, "hq": 720, "lq": 480}
	var cs []candidate
	for k, x := range v.Files {
		if u, ok := x.(string); ok && strings.HasPrefix(u, "http") {
			cs = append(cs, candidate{url: u, height: heights[strings.ToLower(k)], hls: isHLS(u)})
		}
	}
	return cs
}

// getPageRef fetches u as a browser coming from referer would.
func getPageRef(ctx context.Context, u, referer string) (string, error) {
	c := *searchClient
	c.Timeout = 20 * time.Second
	return getPageWithHeaders(ctx, &c, u, map[string]string{"Referer": referer})
}

type ctxJarKey struct{}

// pageClient is the client a resolve uses: one cookie jar per resolve, so the cookies the site
// sets while its page loads go with the stream.
func pageClient(ctx context.Context) *http.Client {
	if c, ok := ctx.Value(ctxJarKey{}).(*http.Client); ok {
		return c
	}
	c := *searchClient
	c.Timeout = 20 * time.Second
	return &c
}

// TXXX-platform players embedded from mirror domains yt-dlp doesn't list: the same video ID plays
// on txxx.com, which it reads
var reTxxxMirror = regexp.MustCompile(`^https?://(?:www\.)?(?:videotxxx\.com|txxx\.me|txxx\.tube|videotxxx\.me)/embed/(\d+)`)

func txxxEmbed(f string) string {
	if m := reTxxxMirror.FindStringSubmatch(f); m != nil {
		return "https://txxx.com/embed/" + m[1] + "/"
	}
	return f
}

// hostOf: a URL's host without "www.".
func hostOf(s string) string {
	if p, err := url.Parse(s); err == nil {
		return strings.TrimPrefix(p.Hostname(), "www.")
	}
	return ""
}

// sameSite: same host, or sister domains of one site (drtuber.com / drtuber.desi).
func sameSite(a, b string) bool {
	ha, hb := hostOf(a), hostOf(b)
	return ha == hb || strings.SplitN(ha, ".", 2)[0] == strings.SplitN(hb, ".", 2)[0]
}

// resolveFromPage finds a playable stream on a video page (depth: embed pages followed so far).
// ref is the page that embeds this one ("" for the video page itself).
func resolveFromPage(ctx context.Context, page, ref string, depth int) (*webStream, error) {
	var jar http.CookieJar
	if _, ok := ctx.Value(ctxJarKey{}).(*http.Client); !ok {
		var c *http.Client
		c, jar = jarClient()
		ctx = context.WithValue(ctx, ctxJarKey{}, c)
	} else {
		jar = ctx.Value(ctxJarKey{}).(*http.Client).Jar
	}
	if ref == "" {
		ref = page
	}
	body, err := getPageWithHeaders(ctx, pageClient(ctx), page, map[string]string{"Referer": ref})
	if err != nil && !strings.HasPrefix(err.Error(), "HTTP ") && ctx.Err() == nil {
		// a dropped connection (EOF, reset) is often a one-off: ask once more
		body, err = getPageWithHeaders(ctx, pageClient(ctx), page, map[string]string{"Referer": ref})
	}
	if err != nil {
		if m := reNoodle.FindStringSubmatch(page); m != nil && depth == 0 {
			return resolveFromPage(ctx, "https://mat6tube.com/watch/"+m[1], "", depth)
		}
		return nil, err
	}
	if cs := pageCandidates(ctx, page, body); len(cs) > 0 {
		c := cs[0]
		s := &webStream{URL: c.url, Height: c.height, at: time.Now(), Cookies: cookieHeader(jar, c.url), Direct: true,
			Headers: map[string]string{"User-Agent": browserUA, "Referer": page},
			Quals:   pageQualities(cs, func(u string) string { return cookieHeader(jar, u) })}
		// on the video page itself, a link that turns out not to be a video gives way to the
		// players the page embeds (below); embed pages are checked by their caller
		if depth > 0 || checkStream(ctx, page, s) == nil {
			return s, nil
		}
	}
	if depth >= 1 {
		return nil, errors.New("no stream found on the page")
	}
	// players embedded in the page: one from a video host first (the site's own embed page often
	// only wraps that player), then the site's own embed page
	var own, other []string
	for _, m := range reIframe.FindAllStringSubmatch(body, -1) {
		f := absURL(page, html.UnescapeString(m[1]))
		path := f
		if p, err := url.Parse(f); err == nil {
			path = p.Host + p.Path // a tracking query (?promo=...) doesn't make a player an ad
		}
		if reNotMain.MatchString(path) || !strings.HasPrefix(f, "http") {
			continue
		}
		if sameSite(f, page) {
			if strings.Contains(f, "/embed") {
				own = append(own, f)
			}
		} else if strings.Contains(f, "/e") {
			other = append(other, f)
		}
	}
	// each embedded player's stream is checked before it is taken (a generic reader can pick a
	// link that is only a web page); a player that fails gives way to the next
	ok := func(s *webStream, f string) bool {
		if s.Headers["User-Agent"] == "" && s.Headers["user-agent"] == "" {
			s.Headers["User-Agent"] = browserUA
		}
		return checkStream(ctx, f, s) == nil
	}
	for _, f := range other {
		f = txxxEmbed(f)
		s, err := resolveYtdlp(ctx, f)
		if err == nil {
			if s.Headers == nil {
				s.Headers = map[string]string{}
			}
			if s.Headers["Referer"] == "" && s.Headers["referer"] == "" {
				s.Headers["Referer"] = f // the video host serves its own player
			}
			s.Direct = true
			if ok(s, f) {
				return s, nil
			}
		}
		// yt-dlp doesn't know this player: read its page as for the site's own
		if s, err := resolveFromPage(ctx, f, page, depth+1); err == nil && ok(s, f) {
			return s, nil
		}
	}
	for _, f := range own {
		if s, err := resolveFromPage(ctx, f, page, depth+1); err == nil && ok(s, f) {
			return s, nil
		}
	}
	return nil, errors.New("no stream found on the page")
}
