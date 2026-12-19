package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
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
	Size       int64  `json:"size"`
	Seeds      int    `json:"seeds"`
	Leech      int    `json:"leech"`
	Files      int    `json:"files"`
	Date       int64  `json:"date"`
	Source     string `json:"source"`
}

type provider struct {
	name string
	fn   func(ctx context.Context, q string) ([]Result, error)
}

var providers = []provider{
	{"apibay", searchApibay},
	{"archive.org", searchArchive},
	{"yts", searchYTS},
	{"nyaa", searchNyaa},
}

var searchClient = &http.Client{Timeout: 10 * time.Second}

func getJSON(ctx context.Context, u string, v any) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 SwiftTorr/1.0")
	resp, err := searchClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// Search queries all providers concurrently; failing providers are reported, not fatal.
func Search(q string) ([]Result, map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	var all []Result
	errs := map[string]string{}
	for _, p := range providers {
		wg.Add(1)
		go func(p provider) {
			defer wg.Done()
			r, err := p.fn(ctx, q)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[p.name] = err.Error()
				return
			}
			all = append(all, r...)
		}(p)
	}
	wg.Wait()
	sort.SliceStable(all, func(i, j int) bool { return all[i].Seeds > all[j].Seeds })
	return all, errs
}

func magnetFor(hash, name string) string {
	var b strings.Builder
	b.WriteString("magnet:?xt=urn:btih:" + hash + "&dn=" + url.QueryEscape(name))
	for _, t := range publicTrackers {
		b.WriteString("&tr=" + url.QueryEscape(t))
	}
	return b.String()
}

func atoi(s string) int     { n, _ := strconv.Atoi(s); return n }
func atoi64(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

func searchApibay(ctx context.Context, q string) ([]Result, error) {
	var rows []struct {
		Name     string `json:"name"`
		InfoHash string `json:"info_hash"`
		Seeders  string `json:"seeders"`
		Leechers string `json:"leechers"`
		NumFiles string `json:"num_files"`
		Size     string `json:"size"`
		Added    string `json:"added"`
	}
	if err := getJSON(ctx, "https://apibay.org/q.php?cat=0&q="+url.QueryEscape(q), &rows); err != nil {
		return nil, err
	}
	var out []Result
	for _, r := range rows {
		if r.InfoHash == "" || strings.Trim(r.InfoHash, "0") == "" {
			continue // "No results returned" placeholder
		}
		out = append(out, Result{Title: r.Name, Magnet: magnetFor(r.InfoHash, r.Name), Size: atoi64(r.Size),
			Seeds: atoi(r.Seeders), Leech: atoi(r.Leechers), Files: atoi(r.NumFiles),
			Date: atoi64(r.Added), Source: "apibay"})
	}
	return out, nil
}

func searchArchive(ctx context.Context, q string) ([]Result, error) {
	qq := fmt.Sprintf(`(%s) AND format:"Archive BitTorrent"`, q)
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

func searchYTS(ctx context.Context, q string) ([]Result, error) {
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
	if err := getJSON(ctx, "https://yts.mx/api/v2/list_movies.json?limit=20&query_term="+url.QueryEscape(q), &resp); err != nil {
		return nil, err
	}
	var out []Result
	for _, m := range resp.Data.Movies {
		for _, t := range m.Tors {
			name := fmt.Sprintf("%s [%s %s] [YTS]", m.Title, t.Quality, t.Type)
			out = append(out, Result{Title: name, Magnet: magnetFor(t.Hash, name), Size: t.Size,
				Seeds: t.Seeds, Leech: t.Peers, Date: m.Date, Source: "yts"})
		}
	}
	return out, nil
}

func searchNyaa(ctx context.Context, q string) ([]Result, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://nyaa.si/?page=rss&s=seeders&o=desc&q="+url.QueryEscape(q), nil)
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
		out = append(out, Result{Title: it.Title, Magnet: magnetFor(it.Hash, it.Title), Size: parseSize(it.SizeStr),
			Seeds: atoi(it.Seeders), Leech: atoi(it.Leechers), Date: ts, Source: "nyaa"})
	}
	return out, nil
}

// parseSize turns "1.4 GiB" style strings into bytes.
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
