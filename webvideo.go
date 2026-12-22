package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Web video sites (searched only with Safe search off). Their results are pages, not torrents:
// Play resolves the page's stream with yt-dlp and opens it in the built-in player, Download saves
// it with yt-dlp (see webplay.go). Every site here was checked to answer search without a login
// from a normal connection, and to be playable through yt-dlp.

type webSite struct {
	name   string
	search string         // search URL; %s is the escaped query
	link   *regexp.Regexp // group 1: a result's video page (absolute, or a path under base)
	base   string
	space  string // how the site joins words in a path query ("" = query string, "-" or "+")
}

var webSites = []webSite{
	{name: "XVideos", search: "https://www.xvideos.com/?k=%s", link: regexp.MustCompile(`<p class="title"><a href="(/video\.?[a-z0-9]+/[^"]+)"`), base: "https://www.xvideos.com"},
	{name: "XNXX", search: "https://www.xnxx.com/search/%s", link: regexp.MustCompile(`<p><a href="(/video-[a-z0-9]+/[^"]+)"`), base: "https://www.xnxx.com", space: "+"},
	{name: "PornTrex", search: "https://www.porntrex.com/search/%s/", link: regexp.MustCompile(`<p class="inf"><a href="(https://www\.porntrex\.com/video/\d+/[^"]+)"`), space: "-"},
	{name: "TNAFlix", search: "https://www.tnaflix.com/search?what=%s", link: regexp.MustCompile(`href="(https://www\.tnaflix\.com/[a-z0-9-]+/[^"/]+/video\d+)"`)},
	{name: "YouJizz", search: "https://www.youjizz.com/search/%s-1.html", link: regexp.MustCompile(`href="(/videos/[^"]+-\d+\.html)"`), base: "https://www.youjizz.com", space: "-"},
	{name: "SunPorno", search: "https://www.sunporno.com/search/%s/", link: regexp.MustCompile(`href="(https://www\.sunporno\.com/v/\d+/[^"]+/)"`), space: "-"},
	{name: "ZenPorn", search: "https://zenporn.com/search/%s/", link: regexp.MustCompile(`href="((?:https://zenporn\.com)?/video/\d+/[^"]+/)"`), base: "https://zenporn.com", space: "-"},
	{name: "NoodleMagazine", search: "https://noodlemagazine.com/video/%s", link: regexp.MustCompile(`href="(/watch/-?\d+_\d+)"`), base: "https://noodlemagazine.com", space: "%20"},
	{name: "ThisVid", search: "https://thisvid.com/search/?q=%s", link: regexp.MustCompile(`href="(https://thisvid\.com/videos/[^"]+/)"`)},
	{name: "FreeusePorn", search: "https://www.freeuseporn.com/search/videos/%s/", link: regexp.MustCompile(`href="(/video/\d+/[^"]+)"`), base: "https://www.freeuseporn.com", space: "-"},
	{name: "FPO", search: "https://fpo.xxx/search/%s/", link: regexp.MustCompile(`href="(https://www\.fpo\.xxx/video/\d+/[^"]+/)"`), space: "-"},
	{name: "Fapality", search: "https://r.fapality.com/search/?q=%s", link: regexp.MustCompile(`href="(https://r\.fapality\.com/\d+/)"`)},
	// played through SwiftTorr's own page reader (webfallback.go): yt-dlp can't open these
	{name: "Tube8", search: "https://www.tube8.com/searches.html?q=%s", link: regexp.MustCompile(`href="(/porn-video/\d+/)" class="video-title-text`), base: "https://www.tube8.com"},
	{name: "JosPorn", search: "https://josporn.net/?s=%s", link: regexp.MustCompile(`href="(https://josporn\.net/sex-video-online/[a-z0-9-]+)"`)},
	{name: "Mat6tube", search: "https://mat6tube.com/video/%s", link: regexp.MustCompile(`href="(/watch/-?\d+_\d+)" class="item_link"`), base: "https://mat6tube.com", space: "%20"},
	{name: "DrTuber", search: "https://www.drtuber.com/search/videos/%s", link: regexp.MustCompile(`href="(/video/\d+/[^"]+)"`), base: "https://www.drtuber.com", space: "%20"},
	{name: "PornFlip", search: "https://www.pornflip.com/search?q=%s", link: regexp.MustCompile(`href="(/[A-Za-z0-9_-]{11}/[a-z0-9-]+)"`), base: "https://www.pornflip.com"},
	{name: "Rule34Video", search: "https://rule34video.com/search/%s/", link: regexp.MustCompile(`href="(https://rule34video\.com/video/\d+/[^"]+/)"`), space: "-"},
	{name: "Nuvid", search: "https://www.nuvid.com/search/videos/%s", link: regexp.MustCompile(`href="(/video/\d+/[^"]+)"`), base: "https://www.nuvid.com", space: "%20"},
	{name: "HypnoPorn", search: "https://hypnoporn.net/?s=%s", link: regexp.MustCompile(`href="(https://hypnoporn\.net/[a-z0-9]+-[a-z0-9-]{8,}/)"`)},
	{name: "PornZog", search: "https://pornzog.com/search/%s/", link: regexp.MustCompile(`href="((?:https://pornzog\.com)?/video/\d+/[^"?]+/)"`), base: "https://pornzog.com", space: "%20"},
	{name: "PlayVids", search: "https://www.playvids.com/videos?qry=%s", link: regexp.MustCompile(`href="(/[A-Za-z0-9_-]{11}/[A-Za-z0-9_-]+)"`), base: "https://www.playvids.com"},
}

var (
	reWTitle = regexp.MustCompile(`(?s)title="([^"]{4,300})"`)
	reWAlt   = regexp.MustCompile(`(?s)alt="([^"]{4,300})"`)
	reWThumb = regexp.MustCompile(`(?:data-src|data-lazy|data-original|data-thumb_url|data-mediumthumb|data-poster|poster|src)="((?:https?:)?//[^"]+\.(?:jpe?g|webp|png)[^"]*)"`)
	reWDur   = regexp.MustCompile(`(?:^|[^\d:])((?:\d{1,2}:)?\d{1,2}:\d{2})(?:[^\d:]|$)`)
	reWMin   = regexp.MustCompile(`>\s*(\d{1,3})\s*min\b`)
	reWQual  = regexp.MustCompile(`(?i)\b(2160|1440|1080|720|480|360)p\b|\b(4k|uhd)\b`)
	reWViews = regexp.MustCompile(`(?i)([\d.,\s]+)\s*([km])?\s*(?:views|<span class="icon-f icf-eye">|<i class="fa fa-eye"></i>)`)
)

// parseWebCards reads a site's search page: each result link, with what sits around it in the
// page (title, thumbnail, duration, quality, views). The pages differ in layout, but each card
// keeps these together, so the text between one result link and the next is that result's card.
func parseWebCards(s webSite, page string) []Result {
	locs := s.link.FindAllStringSubmatchIndex(page, -1)
	seen := map[string]bool{}
	var out []Result
	for i, l := range locs {
		u := html.UnescapeString(page[l[2]:l[3]])
		if !strings.HasPrefix(u, "http") {
			u = s.base + u
		}
		if seen[u] {
			continue
		}
		seen[u] = true
		// the card: from a little before this link up to the next different result link
		from := max(l[0]-1500, 0)
		if i > 0 {
			from = max(from, locs[i-1][1])
		}
		to := min(l[1]+1500, len(page))
		for j := i + 1; j < len(locs); j++ {
			if html.UnescapeString(page[locs[j][2]:locs[j][3]]) != page[l[2]:l[3]] {
				to = min(to, locs[j][0])
				break
			}
		}
		card := page[from:to]
		r := Result{Page: u, Source: s.name, Adult: true, Video: true, Category: "XXX · Web video"}
		tail := page[l[0]:to]
		r.Title = cardTitle(tail, card, page[l[2]:l[3]])
		r.Title = strings.Join(strings.Fields(html.UnescapeString(html.UnescapeString(r.Title))), " ")
		if r.Title == "" || nonConsensual(r.Title) {
			continue
		}
		// private videos (only the uploader's friends can watch them) can't be played
		if strings.Contains(tail, `icon-private"`) || strings.Contains(tail, `class="thumb private"`) {
			continue
		}
		if m := reWThumb.FindStringSubmatch(card); m != nil {
			r.Thumb = m[1]
			if strings.HasPrefix(r.Thumb, "//") {
				r.Thumb = "https:" + r.Thumb
			}
		}
		if m := reWDur.FindStringSubmatch(reTags.ReplaceAllString(card, " ")); m != nil {
			r.Duration = clockSecs(m[1])
		} else if m := reWMin.FindStringSubmatch(card); m != nil {
			r.Duration = atoi(m[1]) * 60
		}
		if m := reWQual.FindStringSubmatch(card); m != nil {
			r.Quality = strings.ToLower(m[1] + m[2])
			if r.Quality != "4k" && r.Quality != "uhd" {
				r.Quality += "p"
			} else {
				r.Quality = "2160p"
			}
		}
		if m := reWViews.FindStringSubmatch(card); m != nil {
			r.Views = countOf(m[1], m[2])
		}
		out = append(out, r)
	}
	return out
}

var (
	reWLinkText   = regexp.MustCompile(`(?s)<a\s[^>]*>((?:[^<]|<(?:mark|strong|b|em|span)[^>]*>|</(?:mark|strong|b|em|span)>){4,400}?)</a>`)
	genericAlt    = regexp.MustCompile(`(?i)^\s*(thumb|thumbnail|preview|image|img|poster|video|preview available on hover)\s*$`)
	reLabelPrefix = regexp.MustCompile(`^(?i)(porn videos|hd videos|new videos)\s*`)
)

// cardTitle picks a result's title: the link's title attribute, else the text of a link in the
// card, else an image's alt text (when it is not a placeholder like "Thumb").
func cardTitle(tail, card, href string) string {
	if a := strings.Index(tail, ">"); a > 0 {
		if m := reWTitle.FindStringSubmatch(tail[:a]); m != nil { // on the link itself
			return m[1]
		}
	}
	for _, m := range reWLinkText.FindAllStringSubmatch(card, -1) {
		if !strings.Contains(m[0][:min(len(m[0]), strings.Index(m[0], ">")+1)], href) {
			continue // a link to something else (filters, uploader, tags)
		}
		if t := strings.TrimSpace(reTags.ReplaceAllString(m[1], "")); len(t) >= 4 && !reWDur.MatchString(" "+t+" ") && !genericAlt.MatchString(t) && !strings.Contains(strings.ToLower(t), "preview available") {
			return reLabelPrefix.ReplaceAllString(t, "")
		}
	}
	if m := reWTitle.FindStringSubmatch(tail); m != nil {
		return m[1]
	}
	for _, m := range reWAlt.FindAllStringSubmatch(card, -1) {
		if !genericAlt.MatchString(m[1]) {
			return m[1]
		}
	}
	return ""
}

// reNonConsent matches titles that say outright that the people in them did not consent (filmed
// in secret, forced, shared without consent) or are under age. Such results are dropped from web
// video results always, Safe search or not.
var reNonConsent = regexp.MustCompile(`(?i)\b(leak(ed|s)?|hidden[\s-]?cam(era)?s?|spy[\s-]?cam(era)?s?|voyeur\w*|candid|peeping|peep[\s-]?hole|creep[\s-]?shots?|up[\s-]?skirts?|down[\s-]?blouse|toilets?|restrooms?|changing[\s-]?rooms?|locker[\s-]?rooms?|secretly[\s-]?(filmed|recorded|taped)|caught[\s-]?on[\s-]?(cam|camera|tape)|without[\s-]?(her|his|their)?[\s-]?(knowledge|consent)|unaware|revenge[\s-]?porn|non[\s-]?consensual|rap(e|ed|ing)|drugged|blackmail(ed)?|molest\w*|chikan|grop(e|ed|ing)|under[\s-]?age|jail[\s-]?bait|pre[\s-]?teens?|loli(con)?|shota(con)?|minors?|child(ren)?|kids?|school[\s-]?(girl|boy)s?|(elementary|middle|high)[\s-]?school|(1[0-7]|[1-9])[\s-]?(yo|y/o|yrs?[\s-]?old|years?[\s-]?old))\b`)

func nonConsensual(title string) bool { return reNonConsent.MatchString(title) }

// slugWords: the words of a page address's path ("/videos/some-title/" -> "videos some title").
func slugWords(page string) string {
	if p, err := url.Parse(page); err == nil {
		page = p.Path
	}
	return strings.NewReplacer("-", " ", "_", " ", "/", " ", "+", " ").Replace(page)
}

// getPageSlow is getPage with the longer wait some video sites need.
func getPageSlow(ctx context.Context, u string) (string, error) {
	c := *searchClient
	c.Timeout = 16 * time.Second
	return getPageWith(ctx, &c, u)
}

// clockSecs turns "1:02:03" / "23:42" into seconds.
func clockSecs(s string) int {
	n := 0
	for _, p := range strings.Split(s, ":") {
		n = n*60 + atoi(p)
	}
	return n
}

func countOf(num, unit string) int64 {
	num = strings.NewReplacer(",", "", " ", "", "\u00a0", "").Replace(strings.TrimSpace(num))
	v, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0
	}
	switch strings.ToLower(unit) {
	case "k":
		v *= 1e3
	case "m":
		v *= 1e6
	}
	return int64(v)
}

func webQuery(s webSite, q string) string {
	switch s.space {
	case "":
		return url.QueryEscape(q)
	case "%20":
		return url.PathEscape(q)
	default:
		return strings.ReplaceAll(url.PathEscape(strings.Join(strings.Fields(q), " ")), "%20", s.space)
	}
}

func searchWebSite(ctx context.Context, s webSite, q string) ([]Result, error) {
	page, err := getPageSlow(ctx, strings.Replace(s.search, "%s", webQuery(s, q), 1))
	if err != nil {
		return nil, err
	}
	return parseWebCards(s, page), nil
}

// ---- sites with a JSON API ----

func searchEporner(ctx context.Context, q string) ([]Result, error) {
	var v struct {
		Videos []struct {
			Title     string `json:"title"`
			URL       string `json:"url"`
			LengthSec int    `json:"length_sec"`
			Views     int64  `json:"views"`
			Added     string `json:"added"`
			Thumb     struct {
				Src string `json:"src"`
			} `json:"default_thumb"`
		} `json:"videos"`
	}
	u := "https://www.eporner.com/api/v2/video/search/?per_page=60&thumbsize=big&order=top-weekly&format=json&query=" + url.QueryEscape(q)
	if err := getJSON(ctx, u, &v); err != nil {
		return nil, err
	}
	var out []Result
	for _, x := range v.Videos {
		if nonConsensual(x.Title) {
			continue
		}
		r := Result{Title: html.UnescapeString(x.Title), Page: x.URL, Source: "Eporner", Adult: true, Video: true, Category: "XXX · Web video",
			Duration: x.LengthSec, Views: x.Views, Thumb: x.Thumb.Src}
		if t, err := time.Parse("2006-01-02 15:04:05", x.Added); err == nil {
			r.Date = t.Unix()
		}
		out = append(out, r)
	}
	return out, nil
}

func searchRedTube(ctx context.Context, q string) ([]Result, error) {
	var v struct {
		Videos []struct {
			Video struct {
				Title    string `json:"title"`
				URL      string `json:"url"`
				Duration string `json:"duration"`
				Views    int64  `json:"views"`
				Date     string `json:"publish_date"`
				Thumb    string `json:"default_thumb"`
			} `json:"video"`
		} `json:"videos"`
	}
	u := "https://api.redtube.com/?data=redtube.Videos.searchVideos&output=json&thumbsize=big&search=" + url.QueryEscape(q)
	if err := getJSON(ctx, u, &v); err != nil {
		return nil, err
	}
	var out []Result
	for _, x := range v.Videos {
		if nonConsensual(x.Video.Title) {
			continue
		}
		r := Result{Title: html.UnescapeString(x.Video.Title), Page: x.Video.URL, Source: "RedTube", Adult: true, Video: true, Category: "XXX · Web video",
			Duration: clockSecs(x.Video.Duration), Views: x.Video.Views, Thumb: x.Video.Thumb}
		if t, err := time.Parse("2006-01-02 15:04:05", x.Video.Date); err == nil {
			r.Date = t.Unix()
		}
		out = append(out, r)
	}
	return out, nil
}

// TXXX and its sister sites share one JSON search API (the one their own pages use).
var txxxSites = []struct{ name, host string }{
	{"TXXX", "txxx.com"}, {"HClips", "hclips.com"}, {"HotMovs", "hotmovs.com"}, {"Upornia", "upornia.com"},
	{"HDZog", "hdzog.com"}, {"TubePornClassic", "tubepornclassic.com"}, {"VXXX", "vxxx.com"},
}

func searchTXXX(ctx context.Context, name, host, q string) ([]Result, error) {
	var v struct {
		Videos []struct {
			ID       string `json:"video_id"`
			Title    string `json:"title"`
			Dir      string `json:"dir"`
			Duration string `json:"duration"`
			Views    string `json:"video_viewed"`
			Date     string `json:"post_date"`
			Thumb    string `json:"scr"`
			Props    any    `json:"props"` // {"hd":"1",…}, or [] when there are none
		} `json:"videos"`
	}
	u := "https://" + host + "/api/videos2.php?params=14400/str/relevance/60/search..1.all..&s=" + url.QueryEscape(q)
	body, err := getPageWithHeaders(ctx, searchClient, u, map[string]string{"Referer": "https://" + host + "/search/?s=" + url.QueryEscape(q)})
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return nil, err
	}
	var out []Result
	for _, x := range v.Videos {
		t := html.UnescapeString(x.Title)
		if t == "" || x.ID == "" || nonConsensual(t) {
			continue
		}
		r := Result{Title: t, Page: "https://" + host + "/videos/" + x.ID + "/" + x.Dir + "/", Thumb: x.Thumb, Duration: clockSecs(x.Duration),
			Views: atoi64(x.Views), Source: name, Adult: true, Video: true, Category: "XXX · Web video"}
		if p, ok := x.Props.(map[string]any); ok && fmt.Sprint(p["hd"]) == "1" {
			r.Quality = "720p"
		}
		if d, err := time.Parse("2006-01-02 15:04:05", x.Date); err == nil {
			r.Date = d.Unix()
		}
		out = append(out, r)
	}
	return out, nil
}

// xHamster's search page carries its results as JSON.
var reXHItem = regexp.MustCompile(`"duration":(\d+),"created":(\d+),"title":"((?:[^"\\]|\\.)*)".{0,400}?"pageURL":"(https:\\?/\\?/xhamster\.com\\?/videos\\?/[^"]+)","thumbURL":"([^"]+)"`)

func parseXHamster(page string) []Result {
	var out []Result
	seen := map[string]bool{}
	for _, m := range reXHItem.FindAllStringSubmatch(page, -1) {
		var title, pageURL, thumb string
		_ = json.Unmarshal([]byte(`"`+m[3]+`"`), &title)
		_ = json.Unmarshal([]byte(`"`+m[4]+`"`), &pageURL)
		_ = json.Unmarshal([]byte(`"`+m[5]+`"`), &thumb)
		if title == "" || seen[pageURL] || nonConsensual(title) {
			continue
		}
		seen[pageURL] = true
		out = append(out, Result{Title: title, Page: pageURL, Thumb: thumb, Duration: atoi(m[1]), Date: atoi64(m[2]),
			Source: "xHamster", Adult: true, Video: true, Category: "XXX · Web video"})
	}
	return out
}

func searchXHamster(ctx context.Context, q string) ([]Result, error) {
	page, err := getPage(ctx, "https://xhamster.com/search/"+url.PathEscape(q))
	if err != nil {
		return nil, err
	}
	return parseXHamster(page), nil
}

// webProvidersFn lists the web video sources (a variable so tests can run offline).
var webProvidersFn = webProviders

// webProviders are added to a search with Safe search off, for "any" or video.
func webProviders() []provider {
	ps := []provider{
		{"eporner", func(ctx context.Context, o SearchOpts) ([]Result, error) { return searchEporner(ctx, o.Query) }},
		{"redtube", func(ctx context.Context, o SearchOpts) ([]Result, error) { return searchRedTube(ctx, o.Query) }},
		{"xhamster", func(ctx context.Context, o SearchOpts) ([]Result, error) { return searchXHamster(ctx, o.Query) }},
	}
	for _, t := range txxxSites {
		t := t
		ps = append(ps, provider{strings.ToLower(t.name), func(ctx context.Context, o SearchOpts) ([]Result, error) {
			return searchTXXX(ctx, t.name, t.host, o.Query)
		}})
	}
	for _, s := range webSites {
		s := s
		ps = append(ps, provider{strings.ToLower(s.name), func(ctx context.Context, o SearchOpts) ([]Result, error) {
			return searchWebSite(ctx, s, o.Query)
		}})
	}
	return ps
}

// ---- full cuts first ----

var reNoise = regexp.MustCompile(`(?i)\b(full|hd|4k|uhd|\d{3,4}p|xxx|porn|video|scene|mp4|new|hot|sexy|free|official|trailer|preview|clip|part|\d+(\.\d+)?\s*(min|mins|minutes))\b`)

func titleKey(t string) map[string]bool {
	k := map[string]bool{}
	for _, w := range words(reNoise.ReplaceAllString(t, " ")) {
		if len(w) > 2 {
			k[w] = true
		}
	}
	return k
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	n := 0
	for w := range a {
		if b[w] {
			n++
		}
	}
	return float64(n) / float64(len(a)+len(b)-n)
}

// rankWeb groups the same video posted on several sites (similar titles) and orders the web
// results so the full-length cut of each comes first: groups by their longest version (and
// popularity), each group longest first. Shorter copies of a video whose full cut is listed, and
// short clips, are marked Short.
func rankWeb(rs []Result) []Result {
	type group struct {
		items []Result
		keys  map[string]bool
	}
	var gs []*group
	for _, r := range rs {
		if nonConsensual(r.Title) || nonConsensual(slugWords(r.Page)) {
			continue // every web source passes through here: the page address counts too
		}
		k := titleKey(r.Title)
		var g *group
		for _, x := range gs {
			if jaccard(k, x.keys) >= 0.6 {
				g = x
				break
			}
		}
		if g == nil {
			g = &group{keys: k}
			gs = append(gs, g)
		}
		g.items = append(g.items, r)
	}
	score := func(g *group) float64 {
		best := 0.0
		for _, r := range g.items {
			mins := math.Min(float64(r.Duration)/60, 120)
			best = math.Max(best, mins+4*math.Log10(float64(r.Views)+1))
		}
		return best
	}
	sort.SliceStable(gs, func(i, j int) bool { return score(gs[i]) > score(gs[j]) })
	var out []Result
	for _, g := range gs {
		sort.SliceStable(g.items, func(i, j int) bool { return g.items[i].Duration > g.items[j].Duration })
		full := g.items[0].Duration
		for i := range g.items {
			r := &g.items[i]
			r.Short = (i > 0 && full > 0 && r.Duration > 0 && float64(r.Duration) < 0.8*float64(full)) || (r.Duration > 0 && r.Duration < 180)
		}
		out = append(out, g.items...)
	}
	return out
}
