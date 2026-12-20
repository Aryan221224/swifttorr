package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Result is one search hit from any provider.
type Result struct {
	Title      string `json:"title"`
	Magnet     string `json:"magnet,omitempty"`
	TorrentURL string `json:"torrentUrl,omitempty"`
	Hash       string `json:"hash,omitempty"`
	Size       int64  `json:"size"`
	Seeds      int    `json:"seeds"`
	Leech      int    `json:"leech"`
	Files      int    `json:"files"`
	Date       int64  `json:"date"`
	Source     string `json:"source"`
	Category   string `json:"category,omitempty"`
	Video      bool   `json:"video,omitempty"` // playable video: the UI offers Stream / VLC for these
	Adult      bool   `json:"adult,omitempty"` // filed under an adult category by its index
	// web videos (no torrent): the site's video page and what its listing shows
	Page     string `json:"page,omitempty"`
	Thumb    string `json:"thumb,omitempty"`
	Duration int    `json:"duration,omitempty"` // seconds
	Views    int64  `json:"views,omitempty"`
	Quality  string `json:"quality,omitempty"`
	Short    bool   `json:"short,omitempty"` // a shorter copy or clip; the full cut is listed first
}

// SearchOpts: Type is "" (any) or one of audio, video, ebook, software.
// More adds the extra indexes on top of The Pirate Bay (the default source).
type SearchOpts struct {
	Query string
	Type  string
	More  bool
	// Unsafe turns Safe search off: nothing is filtered, adult results included. With Safe
	// search on (the default), results the indexes file under adult categories are hidden.
	Unsafe bool
	// Web: "" searches everything; "none" leaves the web video sites out, "only" searches just
	// them (the UI asks for both halves at once and shows the faster one first).
	Web string
}

const tpbName = "The Pirate Bay"

func normType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "audio", "video", "ebook", "software":
		return strings.ToLower(strings.TrimSpace(t))
	}
	return ""
}

// category codes per backend
var apibayCat = map[string]string{"": "0", "audio": "100", "video": "200", "software": "300", "ebook": "601"}
var knabenCat = map[string][]int{"audio": {1000000}, "video": {2000000}, "software": {4000000}, "ebook": {9000000, 9001000, 9004000}}

type provider struct {
	name string
	fn   func(ctx context.Context, o SearchOpts) ([]Result, error)
}

// Default providers carry The Pirate Bay's catalogue: apibay directly (when it is reachable)
// and Knaben's mirror of it (works where apibay is blocked or down).
var coreProviders = []provider{
	{"apibay", searchApibay},
	{"knaben", searchKnabenTPB},
}

var extraProviders = []provider{
	{"knaben+", searchKnabenOthers},
	{"torrents-csv", searchTorrentsCSV},
	{"yts", searchYTS},
	{"nyaa", searchNyaa},
	{"sukebei", searchSukebei}, // only with Safe search off
	{"archive.org", searchArchive},
	{"bitsearch", searchBitSearch},
	{"rutor", searchRutor},
	{"tokyotosho", searchTokyoTosho},
	{"xxxclub", searchXXXClub}, // only with Safe search off
	{"kickass", searchKat},
}

var searchClient = &http.Client{Timeout: 10 * time.Second}

func doReq(ctx context.Context, method, u string, body []byte, hdr map[string]string) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 SwiftTorr/1.2")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := searchClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

func getJSON(ctx context.Context, u string, v any) error {
	b, err := doReq(ctx, "GET", u, nil, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

var nonAlnum = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func words(s string) []string {
	return strings.Fields(strings.ToLower(nonAlnum.ReplaceAllString(s, " ")))
}

// matchesAll: every query word must appear in the title (the way TPB's own search works).
func matchesAll(title string, q []string) bool {
	t := " " + strings.Join(words(title), " ") + " "
	for _, w := range q {
		if !strings.Contains(t, " "+w) {
			return false
		}
	}
	return true
}

var (
	reSitePrefix = regexp.MustCompile(`(?i)^\s*(www\.)?[a-z0-9-]+\.(org|com|net|to|me|si)\s+-\s+`)
	reYTSTag     = regexp.MustCompile(`\s*\[YTS[^\]]*\]\s*$`)
	reExt        = regexp.MustCompile(`(?i)\.(mkv|mp4|avi|iso|zip|rar)$`)
)

// tidy decodes HTML entities and stray escapes some indexes leave in names.
func tidy(t string) string {
	t = html.UnescapeString(t)
	t = strings.ReplaceAll(t, `\'`, "'")
	return strings.Join(strings.Fields(t), " ")
}

// cleanTitle drops index-added noise (site prefixes, YTS tags, file extensions).
func cleanTitle(t string) string {
	t = reSitePrefix.ReplaceAllString(t, "")
	t = reYTSTag.ReplaceAllString(t, "")
	t = reExt.ReplaceAllString(t, "")
	return strings.TrimSpace(t)
}

// Search runs the providers concurrently; failing providers are reported, not fatal.
func Search(o SearchOpts) ([]Result, map[string]string) {
	out, errs, _ := SearchCount(o)
	return out, errs
}

// SearchCount is Search that also says how many results Safe search hid.
func SearchCount(o SearchOpts) ([]Result, map[string]string, int) {
	o.Query = strings.TrimSpace(o.Query)
	o.Type = normType(o.Type)
	wait := 14 * time.Second
	if o.Unsafe {
		wait = 18 * time.Second // some video sites are slow to answer
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	var ps []provider
	if o.Web != "only" {
		ps = append(ps, coreProviders...)
		if o.More {
			ps = append(ps, extraProviders...)
		}
	}
	if o.Unsafe && (o.Type == "" || o.Type == "video") && o.Web != "none" {
		ps = append(ps, webProvidersFn()...)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var all []Result
	errs := map[string]string{}
	coreOK := false
	qw := words(o.Query)
	for _, p := range ps {
		wg.Add(1)
		go func(p provider) {
			defer wg.Done()
			r, err := p.fn(ctx, o)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[p.name] = err.Error()
				return
			}
			if p.name == "apibay" || p.name == "knaben" {
				coreOK = true
			}
			for _, x := range r {
				x.Title = tidy(x.Title)
				// web video sites match tags and descriptions too: trust their search
				if x.Page != "" || matchesAll(x.Title, qw) {
					all = append(all, x)
				}
			}
		}(p)
	}
	wg.Wait()
	// de-duplicate by info-hash; first provider in core order (apibay) wins, then higher seeds
	byHash := map[string]int{}
	var out []Result
	for _, x := range all {
		h := strings.ToLower(x.Hash)
		if h != "" {
			if i, ok := byHash[h]; ok {
				if out[i].Source != tpbName && x.Source == tpbName {
					out[i] = x
				}
				continue
			}
			byHash[h] = len(out)
		}
		out = append(out, x)
	}
	hidden := 0
	if !o.Unsafe { // Safe search: drop what the indexes file as adult
		kept := out[:0]
		for _, x := range out {
			if x.Adult {
				hidden++
				continue
			}
			kept = append(kept, x)
		}
		out = kept
	}
	for i := range out {
		out[i].Video = isVideo(out[i], o.Type)
	}
	// torrents by seeds, then the web videos, full cuts first
	var tor, web []Result
	for _, x := range out {
		if x.Page != "" {
			web = append(web, x)
		} else {
			tor = append(tor, x)
		}
	}
	sort.SliceStable(tor, func(i, j int) bool { return tor[i].Seeds > tor[j].Seeds })
	out = append(tor, rankWeb(web)...)
	// one of the two Pirate Bay routes failing is normal (apibay is often blocked): only report
	// them when neither answered
	if coreOK || o.Web == "only" {
		delete(errs, "apibay")
		delete(errs, "knaben")
	}
	return out, errs, hidden
}

func magnetFor(hash, name string) string {
	var b strings.Builder
	b.WriteString("magnet:?xt=urn:btih:" + hash + "&dn=" + url.QueryEscape(name))
	for _, t := range publicTrackers {
		b.WriteString("&tr=" + url.QueryEscape(t))
	}
	return b.String()
}

func searchArchive(ctx context.Context, o SearchOpts) ([]Result, error) {
	q := o.Query
	qq := fmt.Sprintf(`(%s) AND format:"Archive BitTorrent"`, q)
	if mt := map[string]string{"audio": "audio", "video": "movies", "ebook": "texts", "software": "software"}[o.Type]; mt != "" {
		qq += " AND mediatype:" + mt
	}
	u := "https://archive.org/advancedsearch.php?rows=30&output=json&sort[]=downloads+desc" +
		"&fl[]=identifier&fl[]=title&fl[]=item_size&fl[]=publicdate&q=" + url.QueryEscape(qq)
	var resp struct {
		Response struct {
			Docs []struct {
				Identifier string `json:"identifier"`
				Title      any    `json:"title"`
				ItemSize   any    `json:"item_size"`
				PublicDate string `json:"publicdate"`
			} `json:"docs"`
		} `json:"response"`
	}
	if err := getJSON(ctx, u, &resp); err != nil {
		return nil, err
	}
	var out []Result
	for _, d := range resp.Response.Docs {
		title := fmt.Sprint(d.Title)
		if title == "" || title == "<nil>" {
			title = d.Identifier
		}
		var size int64
		switch v := d.ItemSize.(type) {
		case float64:
			size = int64(v)
		case string:
			size = atoi64(v)
		}
		var ts int64
		if t, err := time.Parse(time.RFC3339, d.PublicDate); err == nil {
			ts = t.Unix()
		}
		out = append(out, Result{Title: title, Size: size, Date: ts, Source: "archive.org",
			TorrentURL: fmt.Sprintf("https://archive.org/download/%s/%s_archive.torrent", d.Identifier, d.Identifier)})
	}
	return out, nil
}

func parseSize(s string) int64 {
	f := strings.Fields(s)
	if len(f) != 2 {
		return 0
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0
	}
	mult := map[string]float64{"Bytes": 1, "KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40}[f[1]]
	return int64(v * mult)
}

func atoi(s string) int     { n, _ := strconv.Atoi(s); return n }
func atoi64(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

func searchApibay(ctx context.Context, o SearchOpts) ([]Result, error) {
	// apibay is often slow or blocked; give up early so the mirror can answer
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var rows []struct {
		Name     string `json:"name"`
		InfoHash string `json:"info_hash"`
		Seeders  string `json:"seeders"`
		Leechers string `json:"leechers"`
		NumFiles string `json:"num_files"`
		Size     string `json:"size"`
		Added    string `json:"added"`
		Category string `json:"category"`
	}
	// TPB files adult content under 5xx and leaves it out of other searches (even "all"), so it
	// is asked for separately: shown with Safe search off, counted as hidden with it on.
	cats := []string{apibayCat[o.Type]}
	if o.Type == "video" || o.Type == "" {
		cats = append(cats, "500")
	}
	var out []Result
	for _, cat := range cats {
		rows = rows[:0]
		if err := getJSON(ctx, "https://apibay.org/q.php?cat="+cat+"&q="+url.QueryEscape(o.Query), &rows); err != nil {
			if len(out) > 0 {
				break
			}
			return nil, err
		}
		for _, r := range rows {
			if r.InfoHash == "" || strings.Trim(r.InfoHash, "0") == "" {
				continue // "No results returned" placeholder
			}
			if cat == "500" && o.Type == "video" && !tpbAdultVideo(r.Category) {
				continue // adult pictures / games aren't videos
			}
			out = append(out, Result{Title: r.Name, Hash: r.InfoHash, Magnet: magnetFor(r.InfoHash, r.Name), Size: atoi64(r.Size),
				Seeds: atoi(r.Seeders), Leech: atoi(r.Leechers), Files: atoi(r.NumFiles),
				Date: atoi64(r.Added), Source: tpbName, Category: tpbCategory(r.Category), Adult: strings.HasPrefix(r.Category, "5")})
		}
	}
	return out, nil
}

// tpbAdultVideo: TPB 501 movies, 505 HD movies, 506 clips, 507 UHD movies.
func tpbAdultVideo(c string) bool { return c == "501" || c == "505" || c == "506" || c == "507" }

// tpbCategory turns The Pirate Bay's numeric category (2xx = video) into a label.
func tpbCategory(c string) string {
	if c == "" {
		return ""
	}
	switch c[0] {
	case '1':
		return "Audio"
	case '2':
		return "Video"
	case '3':
		return "Applications"
	case '4':
		return "Games"
	case '5':
		if tpbAdultVideo(c) {
			return "Video (adult)"
		}
		return "Adult"
	}
	return ""
}

var videoTitleRe = regexp.MustCompile(`(?i)\b(2160p|1080p|720p|480p|4k|uhd|bluray|blu-ray|brrip|bdrip|webrip|web-dl|hdrip|dvdrip|hdtv|hdcam|telesync|x264|x265|h\.?264|h\.?265|hevc|remux|s\d{1,2}e\d{1,3})\b`)

// isVideo says whether a result is a playable video, so the UI can offer Stream / VLC.
func isVideo(r Result, typ string) bool {
	if typ == "video" {
		return true
	}
	switch r.Source {
	case "yts", "nyaa":
		return true
	}
	c := strings.ToLower(r.Category)
	if r.Adult { // adult indexes file video under their own categories
		return strings.Contains(c, "video") || strings.Contains(c, "movie") || strings.Contains(c, "clip") || videoTitleRe.MatchString(r.Title)
	}
	switch {
	case strings.HasPrefix(c, "movies"), strings.HasPrefix(c, "tv"), strings.HasPrefix(c, "anime"), strings.HasPrefix(c, "video"):
		return true
	case c != "":
		return false // categorised as audio, books, software, games...
	}
	return videoTitleRe.MatchString(r.Title)
}

type knabenHit struct {
	Title    string `json:"title"`
	Hash     string `json:"hash"`
	Magnet   string `json:"magnetUrl"`
	Bytes    int64  `json:"bytes"`
	Seeders  int    `json:"seeders"`
	Peers    int    `json:"peers"`
	Date     string `json:"date"`
	Tracker  string `json:"tracker"`
	Category string `json:"category"`
}

func knabenQuery(ctx context.Context, o SearchOpts) ([]knabenHit, error) {
	req := map[string]any{
		"search_type": "100%", "search_field": "title", "query": o.Query,
		"order_by": "seeders", "order_direction": "desc", "from": 0, "size": 300,
		"hide_unsafe": false, "hide_xxx": false, // Safe search is applied by SwiftTorr, see Search
	}
	// With Safe search off, Videos asks for every category: adult video is filed under its own
	// category, not under Video. catDenied still drops what clearly isn't video.
	if c := knabenCat[o.Type]; c != nil && !(o.Unsafe && o.Type == "video") {
		req["categories"] = c
	}
	b, _ := json.Marshal(req)
	raw, err := doReq(ctx, "POST", "https://api.knaben.org/v1", b, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Hits []knabenHit `json:"hits"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	return resp.Hits, nil
}

func knabenResult(h knabenHit, src string) (Result, bool) {
	hash := strings.ToUpper(h.Hash)
	mag := h.Magnet
	if hash == "" && mag != "" {
		if i := strings.Index(strings.ToLower(mag), "btih:"); i >= 0 && len(mag) >= i+45 {
			hash = strings.ToUpper(mag[i+5 : i+45])
		}
	}
	if len(hash) != 40 {
		return Result{}, false // no usable info-hash (some indexes only give redirect links)
	}
	if mag == "" {
		mag = magnetFor(hash, h.Title)
	}
	var ts int64
	if t, err := time.Parse(time.RFC3339, h.Date); err == nil {
		ts = t.Unix()
	}
	return Result{Title: h.Title, Hash: hash, Magnet: mag, Size: h.Bytes, Seeds: h.Seeders, Leech: h.Peers,
		Date: ts, Source: src, Category: h.Category, Adult: adultCatRe.MatchString(h.Category)}, true
}

var adultCatRe = regexp.MustCompile(`(?i)xxx|porn|adult|erotic|hentai|\bjav\b`)

// catDenied drops hits whose category clearly belongs to another type (Knaben files some
// items under several parents, so the server-side filter alone can let strays through).
func catDenied(typ, cat string) bool {
	c := strings.ToLower(cat)
	has := func(prefixes ...string) bool {
		for _, p := range prefixes {
			if strings.HasPrefix(c, p) {
				return true
			}
		}
		return false
	}
	switch typ {
	case "audio":
		return !strings.Contains(c, "audio")
	case "video":
		return has("audio", "books", "pc", "console")
	case "ebook":
		return has("movies", "tv", "audio", "pc", "console", "anime")
	case "software":
		return has("movies", "tv", "audio", "books", "console", "anime") || strings.Contains(c, "games")
	}
	return false
}

func isGame(cat string) bool { return strings.Contains(strings.ToLower(cat), "games") }

func searchKnabenTPB(ctx context.Context, o SearchOpts) ([]Result, error) {
	hits, err := knabenQuery(ctx, o)
	if err != nil {
		return nil, err
	}
	var out []Result
	for _, h := range hits {
		if h.Tracker != tpbName || catDenied(o.Type, h.Category) {
			continue
		}
		if r, ok := knabenResult(h, tpbName); ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func searchKnabenOthers(ctx context.Context, o SearchOpts) ([]Result, error) {
	hits, err := knabenQuery(ctx, o)
	if err != nil {
		return nil, err
	}
	var out []Result
	for _, h := range hits {
		if h.Tracker == tpbName || catDenied(o.Type, h.Category) {
			continue
		}
		if r, ok := knabenResult(h, h.Tracker); ok {
			r.Title = cleanTitle(r.Title)
			out = append(out, r)
		}
	}
	return out, nil
}

func searchTorrentsCSV(ctx context.Context, o SearchOpts) ([]Result, error) {
	if o.Type != "" && o.Type != "video" {
		return nil, fmt.Errorf("no category support")
	}
	var resp struct {
		Torrents []struct {
			Hash    string `json:"infohash"`
			Name    string `json:"name"`
			Size    int64  `json:"size_bytes"`
			Seeders int    `json:"seeders"`
			Leech   int    `json:"leechers"`
			Created int64  `json:"created_unix"`
		} `json:"torrents"`
	}
	if err := getJSON(ctx, "https://torrents-csv.com/service/search?size=100&q="+url.QueryEscape(o.Query), &resp); err != nil {
		return nil, err
	}
	var out []Result
	for _, t := range resp.Torrents {
		name := cleanTitle(t.Name)
		out = append(out, Result{Title: name, Hash: strings.ToUpper(t.Hash), Magnet: magnetFor(t.Hash, name), Size: t.Size,
			Seeds: t.Seeders, Leech: t.Leech, Date: t.Created, Source: "torrents-csv"})
	}
	return out, nil
}

var ytsHosts = []string{"yts.bz", "yts.mx", "yts.lt"}

func searchYTS(ctx context.Context, o SearchOpts) ([]Result, error) {
	if o.Type != "" && o.Type != "video" {
		return nil, fmt.Errorf("video only")
	}
	var resp struct {
		Data struct {
			Movies []struct {
				Title string `json:"title_long"`
				Date  int64  `json:"date_uploaded_unix"`
				Tors  []struct {
					Hash    string `json:"hash"`
					Quality string `json:"quality"`
					Type    string `json:"type"`
					Seeds   int    `json:"seeds"`
					Peers   int    `json:"peers"`
					Size    int64  `json:"size_bytes"`
				} `json:"torrents"`
			} `json:"movies"`
		} `json:"data"`
	}
	var err error
	for _, h := range ytsHosts { // some hosts are blocked by DNS or ISP; try the next one
		var r2 = resp
		err = getJSON(ctx, "https://"+h+"/api/v2/list_movies.json?limit=20&query_term="+url.QueryEscape(o.Query), &r2)
		if err == nil {
			resp = r2
			break
		}
	}
	if err != nil {
		return nil, err
	}
	var out []Result
	for _, m := range resp.Data.Movies {
		for _, t := range m.Tors {
			name := fmt.Sprintf("%s [%s] [%s]", m.Title, t.Quality, t.Type)
			out = append(out, Result{Title: name, Hash: strings.ToUpper(t.Hash), Magnet: magnetFor(t.Hash, name), Size: t.Size,
				Seeds: t.Seeds, Leech: t.Peers, Date: m.Date, Source: "yts"})
		}
	}
	return out, nil
}

func searchNyaa(ctx context.Context, o SearchOpts) ([]Result, error) {
	return searchNyaaAt(ctx, o, "https://nyaa.si", "nyaa")
}

// searchSukebei is Nyaa's adult index; it is only searched with Safe search off.
func searchSukebei(ctx context.Context, o SearchOpts) ([]Result, error) {
	if !o.Unsafe {
		return nil, nil
	}
	if o.Type != "" && o.Type != "video" {
		return nil, nil
	}
	return searchNyaaAt(ctx, o, "https://sukebei.nyaa.si", "sukebei")
}

func searchNyaaAt(ctx context.Context, o SearchOpts, base, src string) ([]Result, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", base+"/?page=rss&s=seeders&o=desc&q="+url.QueryEscape(o.Query), nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 SwiftTorr/1.0")
	resp, err := searchClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var feed struct {
		Items []struct {
			Title    string `xml:"title"`
			Link     string `xml:"link"`
			Seeders  string `xml:"https://nyaa.si/xmlns/nyaa seeders"`
			Leechers string `xml:"https://nyaa.si/xmlns/nyaa leechers"`
			Hash     string `xml:"https://nyaa.si/xmlns/nyaa infoHash"`
			SizeStr  string `xml:"https://nyaa.si/xmlns/nyaa size"`
			PubDate  string `xml:"pubDate"`
		} `xml:"channel>item"`
	}
	if err := xml.NewDecoder(resp.Body).Decode(&feed); err != nil {
		return nil, err
	}
	var out []Result
	for _, it := range feed.Items {
		var ts int64
		if t, err := time.Parse(time.RFC1123Z, it.PubDate); err == nil {
			ts = t.Unix()
		}
		out = append(out, Result{Title: it.Title, Hash: strings.ToUpper(it.Hash), Magnet: magnetFor(it.Hash, it.Title), Size: parseSize(it.SizeStr),
			Seeds: atoi(it.Seeders), Leech: atoi(it.Leechers), Date: ts, Source: src, Adult: src == "sukebei"})
	}
	return out, nil
}
