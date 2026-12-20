package main

import (
	"context"
	"encoding/base32"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// More search sources (used with "More sources"). Each was checked to answer without a login;
// sites that block automated requests (BT4G, 1337x and LimeTorrents directly, BTDigg, ...) are
// reached through Knaben's index instead where possible.

const browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131 Safari/537.36"

func getPage(ctx context.Context, u string) (string, error) { return getPageWith(ctx, searchClient, u) }

func getPageWith(ctx context.Context, cl *http.Client, u string) (string, error) {
	return getPageWithHeaders(ctx, cl, u, nil)
}

func getPageWithHeaders(ctx context.Context, cl *http.Client, u string, hdr map[string]string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var b strings.Builder
	buf := make([]byte, 64<<10)
	for b.Len() < 8<<20 {
		n, err := resp.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return b.String(), nil
}

// sizeOf parses "2.26 GB", "11.55 GB", "8.49MB", "700 MiB".
var reSize = regexp.MustCompile(`(?i)([\d.]+)\s*([KMGT])i?B`)

func sizeOf(s string) int64 {
	m := reSize.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	return int64(v * float64(map[string]int64{"K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40}[strings.ToUpper(m[2])]))
}

var reBtih = regexp.MustCompile(`(?i)btih:([0-9a-f]{40}|[a-z2-7]{32})`)

// hashFromMagnet returns the hex info-hash of a magnet link (base32 hashes are converted).
func hashFromMagnet(m string) string {
	x := reBtih.FindStringSubmatch(m)
	if x == nil {
		return ""
	}
	h := x[1]
	if len(h) == 32 {
		b, err := base32.StdEncoding.DecodeString(strings.ToUpper(h))
		if err != nil || len(b) != 20 {
			return ""
		}
		h = hex.EncodeToString(b)
	}
	return strings.ToUpper(h)
}

// ---- BitSearch (bitsearch.to): a large index of DHT and site torrents ----

var (
	reBsCard  = regexp.MustCompile(`torrent-result-card`)
	reBsTitle = regexp.MustCompile(`(?s)<h3[^>]*>\s*<a href="/torrent/[^"]*"[^>]*>(.*?)</a>`)
	reBsCat   = regexp.MustCompile(`fa-file[^>]*></i>\s*<span>([^<]+)</span>`)
	reBsSize  = regexp.MustCompile(`fa-download"></i>\s*<span>([^<]+)</span>`)
	reBsDate  = regexp.MustCompile(`fa-calendar"></i>\s*<span>([^<]+)</span>`)
	reBsSeed  = regexp.MustCompile(`data-swarm-field="seeders">(\d+)`)
	reBsLeech = regexp.MustCompile(`data-swarm-field="leechers">(\d+)`)
	reBsMag   = regexp.MustCompile(`href="(magnet:[^"]+)"`)
)

func parseBitSearch(page string) []Result {
	var out []Result
	idx := reBsCard.FindAllStringIndex(page, -1)
	for i, loc := range idx {
		end := len(page)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		blk := page[loc[0]:end]
		tm, mm := reBsTitle.FindStringSubmatch(blk), reBsMag.FindStringSubmatch(blk)
		if tm == nil || mm == nil {
			continue
		}
		mag := html.UnescapeString(mm[1])
		h := hashFromMagnet(mag)
		if h == "" {
			continue
		}
		title := strings.TrimSpace(html.UnescapeString(tm[1]))
		r := Result{Title: title, Hash: h, Magnet: magnetFor(h, title), Source: "BitSearch"}
		if m := reBsCat.FindStringSubmatch(blk); m != nil {
			r.Category = strings.TrimSpace(m[1])
		}
		if m := reBsSize.FindStringSubmatch(blk); m != nil {
			r.Size = sizeOf(m[1])
		}
		if m := reBsDate.FindStringSubmatch(blk); m != nil {
			if t, err := time.Parse("1/2/2006", strings.TrimSpace(m[1])); err == nil {
				r.Date = t.Unix()
			}
		}
		if m := reBsSeed.FindStringSubmatch(blk); m != nil {
			r.Seeds = atoi(m[1])
		}
		if m := reBsLeech.FindStringSubmatch(blk); m != nil {
			r.Leech = atoi(m[1])
		}
		r.Adult = adultCatRe.MatchString(r.Category)
		out = append(out, r)
	}
	return out
}

func searchBitSearch(ctx context.Context, o SearchOpts) ([]Result, error) {
	var out []Result
	var firstErr error
	for p := 1; p <= 2; p++ { // 20 per page, sorted by seeders: two pages cover what matters
		u := "https://bitsearch.to/search?q=" + url.QueryEscape(o.Query) + "&sort=seeders&page=" + strconv.Itoa(p)
		page, err := getPage(ctx, u)
		if err != nil {
			firstErr = err
			break
		}
		got := parseBitSearch(page)
		out = append(out, got...)
		if len(got) < 20 {
			break
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return filterType(out, o.Type), nil
}

// ---- Rutor (rutor.info): a big open Russian tracker, many releases in original language ----

var (
	reRuRow   = regexp.MustCompile(`(?s)<tr class="(?:gai|tum)">(.*?)</tr>`)
	reRuMag   = regexp.MustCompile(`href="(magnet:[^"]+)"`)
	reRuTitle = regexp.MustCompile(`<a href="/torrent/\d+/[^"]*">([^<]+)</a>`)
	reRuSize  = regexp.MustCompile(`<td align="right">([\d.]+&nbsp;(?:KB|MB|GB|TB))</td>`)
	reRuSeed  = regexp.MustCompile(`class="green">.*?&nbsp;(\d+)</span>`)
	reRuLeech = regexp.MustCompile(`class="red">&nbsp;(\d+)</span>`)
)

func parseRutor(page string) []Result {
	var out []Result
	for _, m := range reRuRow.FindAllStringSubmatch(page, -1) {
		row := m[1]
		mm, tm := reRuMag.FindStringSubmatch(row), reRuTitle.FindStringSubmatch(row)
		if mm == nil || tm == nil {
			continue
		}
		h := hashFromMagnet(mm[1])
		if h == "" {
			continue
		}
		title := strings.TrimSpace(html.UnescapeString(tm[1]))
		r := Result{Title: title, Hash: h, Magnet: magnetFor(h, title), Source: "Rutor"}
		if s := reRuSize.FindStringSubmatch(row); s != nil {
			r.Size = sizeOf(strings.ReplaceAll(s[1], "&nbsp;", " "))
		}
		if s := reRuSeed.FindStringSubmatch(row); s != nil {
			r.Seeds = atoi(s[1])
		}
		if s := reRuLeech.FindStringSubmatch(row); s != nil {
			r.Leech = atoi(s[1])
		}
		out = append(out, r)
	}
	return out
}

func searchRutor(ctx context.Context, o SearchOpts) ([]Result, error) {
	page, err := getPage(ctx, "http://rutor.info/search/0/0/000/2/"+url.PathEscape(o.Query))
	if err != nil {
		return nil, err
	}
	return filterType(parseRutor(page), o.Type), nil
}

// ---- Tokyo Toshokan (tokyotosho.info): anime, Asian media and music ----

func parseTokyoTosho(b []byte) ([]Result, error) {
	var feed struct {
		Items []struct {
			Category string `xml:"category"`
			Title    string `xml:"title"`
			Desc     string `xml:"description"`
			PubDate  string `xml:"pubDate"`
		} `xml:"channel>item"`
	}
	if err := xml.Unmarshal(b, &feed); err != nil {
		return nil, err
	}
	var out []Result
	for _, it := range feed.Items {
		mm := reBsMag.FindStringSubmatch(it.Desc)
		if mm == nil {
			continue
		}
		h := hashFromMagnet(mm[1])
		if h == "" {
			continue
		}
		r := Result{Title: strings.TrimSpace(it.Title), Hash: h, Magnet: magnetFor(h, it.Title), Source: "Tokyo Toshokan",
			Category: it.Category, Adult: adultCatRe.MatchString(it.Category)}
		if i := strings.Index(it.Desc, "Size:"); i >= 0 {
			r.Size = sizeOf(it.Desc[i:min(len(it.Desc), i+30)])
		}
		if t, err := time.Parse(time.RFC1123, it.PubDate); err == nil {
			r.Date = t.Unix()
		}
		out = append(out, r)
	}
	return out, nil
}

func searchTokyoTosho(ctx context.Context, o SearchOpts) ([]Result, error) {
	page, err := getPage(ctx, "https://www.tokyotosho.info/rss.php?terms="+url.QueryEscape(o.Query))
	if err != nil {
		return nil, err
	}
	r, err := parseTokyoTosho([]byte(page))
	if err != nil {
		return nil, err
	}
	return filterType(r, o.Type), nil
}

// filterType keeps results that fit the chosen type when a source can't filter by itself:
// a result whose category or title clearly says it is something else is dropped.
func filterType(rs []Result, typ string) []Result {
	if typ == "" {
		return rs
	}
	out := rs[:0]
	for _, r := range rs {
		if r.Category != "" && catDenied(typ, r.Category) {
			continue
		}
		if typ == "video" && r.Category == "" && !videoTitleRe.MatchString(r.Title) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// ---- XXXClub (xxxclub.to): adult-only index; searched only with Safe search off ----

var (
	reXCRow   = regexp.MustCompile(`(?s)<li>\s*<span class="catlabe".*?</li>`)
	reXCLink  = regexp.MustCompile(`(?s)<a href="/torrents/details/[^"]+" title="" id="#i([0-9a-fA-F]{40})"[^>]*>(.*?)</a>`)
	reXCCat   = regexp.MustCompile(`(?s)<lable class="catla">(?:<i[^>]*></i>)?\s*([^<]+?)\s*</lable>`)
	reXCSize  = regexp.MustCompile(`class="siz[^"]*">([^<]*)<`)
	reXCSeed  = regexp.MustCompile(`class="see[^"]*">\s*(\d+)`)
	reXCLeech = regexp.MustCompile(`class="lee[^"]*">\s*(\d+)`)
	reXCAdded = regexp.MustCompile(`class="adde[^"]*">\s*([^<]+?)\s*<`)
	reTags    = regexp.MustCompile(`<[^>]+>`)
)

// parseXXXClub reads a search page. Each row also has a decoy link positioned off-screen; only
// the real one points at /torrents/details/ and carries the info-hash in its id.
func parseXXXClub(page string) []Result {
	var out []Result
	for _, row := range reXCRow.FindAllString(page, -1) {
		lm := reXCLink.FindStringSubmatch(row)
		if lm == nil {
			continue
		}
		h := strings.ToUpper(lm[1])
		title := strings.TrimSpace(html.UnescapeString(reTags.ReplaceAllString(lm[2], "")))
		if title == "" {
			continue
		}
		r := Result{Title: title, Hash: h, Magnet: magnetFor(h, title), Source: "XXXClub", Adult: true, Category: "XXX"}
		if c := reXCCat.FindStringSubmatch(row); c != nil {
			r.Category = "XXX · " + strings.TrimSpace(html.UnescapeString(c[1]))
		}
		if s := reXCSize.FindStringSubmatch(row); s != nil {
			r.Size = sizeOf(s[1])
		}
		if s := reXCSeed.FindStringSubmatch(row); s != nil {
			r.Seeds = atoi(s[1])
		}
		if s := reXCLeech.FindStringSubmatch(row); s != nil {
			r.Leech = atoi(s[1])
		}
		if s := reXCAdded.FindStringSubmatch(row); s != nil {
			if t, err := time.Parse("02 Jan 2006 15:04:05", s[1]); err == nil {
				r.Date = t.Unix()
			}
		}
		out = append(out, r)
	}
	return out
}

func searchXXXClub(ctx context.Context, o SearchOpts) ([]Result, error) {
	if !o.Unsafe || (o.Type != "" && o.Type != "video") {
		return nil, nil
	}
	page, err := getPage(ctx, "https://xxxclub.to/torrents/search/all/"+url.PathEscape(o.Query))
	if err != nil {
		return nil, err
	}
	rs := parseXXXClub(page)
	if o.Type == "video" { // image sets aren't video
		kept := rs[:0]
		for _, r := range rs {
			if !strings.Contains(strings.ToLower(r.Category), "image") {
				kept = append(kept, r)
			}
		}
		rs = kept
	}
	return rs, nil
}

// ---- Kickass Torrents (kickasstorrents.to): general index with a large XXX section. The list
// has no magnets, so the detail pages of the best-seeded rows are fetched in parallel. ----

var (
	reKatRow   = regexp.MustCompile(`(?s)<tr class="(?:odd|even)"\s*>.*?</tr>`)
	reKatLink  = regexp.MustCompile(`(?s)href="(/[^"]+-t\d+\.html)"\s*class="cellMainLink">(.*?)</a>`)
	reKatCat   = regexp.MustCompile(`(?s)in <span>\s*<strong>\s*<a href="/([a-z0-9-]+)/">\s*([^<]+?)\s*</a>(?:\s*&gt;\s*<a href="[^"]*">\s*([^<]+?)\s*</a>)?`)
	reKatSize  = regexp.MustCompile(`<td class="nobr center">\s*([^<]+?)\s*</td>`)
	reKatSeed  = regexp.MustCompile(`<td class="green center">\s*(\d+)\s*</td>`)
	reKatLeech = regexp.MustCompile(`<td class="red lasttd center">\s*(\d+)\s*</td>`)
	reKatMag   = regexp.MustCompile(`magnet:\?xt=urn:btih:([0-9A-Za-z]{32,40})`)
)

type katRow struct {
	r    Result
	path string
}

func parseKat(page string) []katRow {
	var out []katRow
	for _, row := range reKatRow.FindAllString(page, -1) {
		lm := reKatLink.FindStringSubmatch(row)
		if lm == nil {
			continue
		}
		title := strings.TrimSpace(html.UnescapeString(reTags.ReplaceAllString(lm[2], "")))
		r := Result{Title: title, Source: "Kickass"}
		if c := reKatCat.FindStringSubmatch(row); c != nil {
			r.Category = c[2]
			if c[3] != "" {
				r.Category += " · " + c[3]
			}
			r.Adult = c[1] == "xxx"
		}
		if s := reKatSize.FindStringSubmatch(row); s != nil {
			r.Size = sizeOf(s[1])
		}
		if s := reKatSeed.FindStringSubmatch(row); s != nil {
			r.Seeds = atoi(s[1])
		}
		if s := reKatLeech.FindStringSubmatch(row); s != nil {
			r.Leech = atoi(s[1])
		}
		out = append(out, katRow{r, lm[1]})
	}
	return out
}

const katBase = "https://kickasstorrents.to"

func searchKat(ctx context.Context, o SearchOpts) ([]Result, error) {
	page, err := getPage(ctx, katBase+"/usearch/"+url.PathEscape(o.Query)+"/")
	if err != nil {
		return nil, err
	}
	rows := parseKat(page)
	keep := rows[:0]
	for _, k := range rows {
		if (o.Unsafe || !k.r.Adult) && k.r.Seeds > 0 {
			keep = append(keep, k)
		}
	}
	rows = keep
	sort.Slice(rows, func(i, j int) bool { return rows[i].r.Seeds > rows[j].r.Seeds })
	rows = rows[:min(len(rows), 16)]
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range rows {
		wg.Add(1)
		go func(k *katRow) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			p, err := getPage(ctx, katBase+k.path)
			if err != nil {
				return
			}
			if m := reKatMag.FindStringSubmatch(p); m != nil {
				if h := hashFromMagnet("magnet:?xt=urn:btih:" + m[1]); h != "" {
					k.r.Hash, k.r.Magnet = h, magnetFor(h, k.r.Title)
				}
			}
		}(&rows[i])
	}
	wg.Wait()
	var out []Result
	for _, k := range rows {
		if k.r.Hash != "" {
			out = append(out, k.r)
		}
	}
	return filterType(out, o.Type), nil
}
