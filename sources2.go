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
	"strconv"
	"strings"
	"time"
)

// More search sources (used with "More sources"). Each was checked to answer without a login;
// sites that block automated requests (BT4G, 1337x and LimeTorrents directly, BTDigg, ...) are
// reached through Knaben's index instead where possible.

const browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131 Safari/537.36"

func getPage(ctx context.Context, u string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := searchClient.Do(req)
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
