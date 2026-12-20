package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestNonConsentFilterCoversCovertFilmingAndMinors(t *testing.T) {
	blocked := []string{"Hidden camera in the office", "Voyeur compilation", "Girls in toilet compilation part 3",
		"Locker room cam", "Secretly filmed at home", "Caught on camera", "Schoolgirl uniform", "16 yo", "Upskirt clips",
		"Revenge porn", "Underage", "spycam best of"}
	for _, s := range blocked {
		if !nonConsensual(s) {
			t.Errorf("not blocked: %q", s)
		}
	}
	allowed := []string{"Best compilation 2026", "Amateur couple at home", "Office romance full movie", "Beach day 4K", "Top 100 cumshots"}
	for _, s := range allowed {
		if nonConsensual(s) {
			t.Errorf("blocked wrongly: %q", s)
		}
	}
	// the page address counts too (some titles are blank or generic)
	rs := rankWeb([]Result{{Title: "Compilation", Page: "https://example.com/videos/girls-in-toilet-compilation/"}, {Title: "Compilation 2", Page: "https://example.com/videos/ok/"}})
	if len(rs) != 1 || rs[0].Page != "https://example.com/videos/ok/" {
		t.Fatalf("filter on page address: %+v", rs)
	}
}

func TestParseWebCardsSkipsPrivateVideos(t *testing.T) {
	s := webSite{name: "T", link: regexp.MustCompile(`href="(https://t\.test/videos/[^"]+/)"`)}
	page := `<a href="https://t.test/videos/one/" title="Video number one"><span class="thumb private"><span class="icon-private"></span></span><span class="duration">31:30</span></a>
<a href="https://t.test/videos/two/" title="Video number two"><span class="thumb"></span><span class="duration">10:00</span></a>`
	rs := parseWebCards(s, page)
	if len(rs) != 1 || rs[0].Page != "https://t.test/videos/two/" {
		t.Fatalf("private card kept: %+v", rs)
	}
}

func TestPageCandidatesSkipFileHosts(t *testing.T) {
	body := `<a href="https://k2s.cc/file/abc/Some%20Video.mp4">dl</a> <a href="https://rapidgator.net/file/x/a.mp4">dl</a> "https://cdn.test/v/main_720p.mp4"`
	cs := pageCandidates(context.Background(), "https://page.test/v/1", body)
	if len(cs) != 1 || !strings.Contains(cs[0].url, "cdn.test") {
		t.Fatalf("file hosts not excluded: %+v", cs)
	}
}

// DrTuber-style players load their files from /player_config_json/ with an XHR request.
func TestPlayerConfigJSON(t *testing.T) {
	var gotRef string
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/embed/42", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<script>new Player({configUrl: '/player_config_json/', configData: { vid: 42, aid: 0, domain_id: 0, embed: 1, ref: 'x', check_speed: 0 }});</script>`)
	})
	mux.HandleFunc("/player_config_json/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Requested-With") != "XMLHttpRequest" || r.URL.Query().Get("vid") != "42" {
			fmt.Fprint(w, `[]`)
			return
		}
		gotRef = r.Referer()
		fmt.Fprint(w, `{"files":{"lq":"https:\/\/cdn.test\/mp4_lq\/a.mp4?x=1","hq":"https:\/\/cdn.test\/mp4_hq\/a.mp4?x=1","4k":""}}`)
	})
	s, err := resolveFromPage(context.Background(), srv.URL+"/embed/42", srv.URL+"/video/42/", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.URL, "mp4_hq") || !s.Direct {
		t.Fatalf("got %+v", s)
	}
	if gotRef != srv.URL+"/embed/42" {
		t.Fatalf("config asked with Referer %q", gotRef)
	}
}

// A player embedded from another host is tried before the site's own embed page.
func TestThirdPartyEmbedFirst(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<script>var src="https://hls.test/hls2/01/x_,l,n,.urlset/master.m3u8?t=1";</script>`)
	}))
	defer other.Close()
	otherURL := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	mux := http.NewServeMux()
	site := httptest.NewServer(mux)
	defer site.Close()
	mux.HandleFunc("/video/1/", func(w http.ResponseWriter, r *http.Request) {
		// a tracking query (?promo=) on the player address doesn't make it an ad
		fmt.Fprintf(w, `<iframe src="%s/embed.php?id=1"></iframe><iframe src="%s/e/abc?promo=1&amp;source="></iframe>`, site.URL, otherURL)
	})
	mux.HandleFunc("/embed.php", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<video src="https://cdn.test/wrong.mp4"></video>`)
	})
	s, err := resolveFromPage(context.Background(), site.URL+"/video/1/", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.URL, "hls.test") {
		t.Fatalf("same-site embed won: %s", s.URL)
	}
	if s.Headers["Referer"] != otherURL+"/e/abc?promo=1&source=" {
		t.Fatalf("Referer %q, want the embed URL", s.Headers["Referer"])
	}
}

// A stream that refuses the page as Referer is asked again from the player the page embeds from
// that host, as a browser playing it would.
func TestCheckStreamUsesEmbedReferer(t *testing.T) {
	var embed string
	stream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Referer() != embed {
			w.WriteHeader(403)
			fmt.Fprint(w, "Wrong referer")
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(206)
		fmt.Fprint(w, "x")
	}))
	defer stream.Close()
	streamHost := strings.Replace(stream.URL, "127.0.0.1", "localhost", 1)
	embed = streamHost + "/embed/9/"
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<iframe src="https://ads.test/x"></iframe><iframe src="%s"></iframe>`, embed)
	}))
	defer page.Close()
	s := &webStream{URL: streamHost + "/get_file/1/a.mp4", Headers: map[string]string{"Referer": page.URL + "/v/1", "User-Agent": browserUA}, at: time.Now()}
	if err := checkStream(context.Background(), page.URL+"/v/1", s); err != nil {
		t.Fatal(err)
	}
	if s.Headers["Referer"] != embed || !s.Direct {
		t.Fatalf("Referer %q direct %v", s.Headers["Referer"], s.Direct)
	}
}

// An embedded player whose "stream" is a web page is skipped for the next one.
func TestEmbedWithWebPageStreamSkipped(t *testing.T) {
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			fmt.Fprint(w, "#EXTM3U\n")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html>file locker</html>")
	}))
	defer media.Close()
	mediaURL := strings.Replace(media.URL, "127.0.0.1", "localhost", 1)
	mux := http.NewServeMux()
	hostB := httptest.NewServer(mux)
	defer hostB.Close()
	bURL := strings.Replace(hostB.URL, "127.0.0.1", "localhost", 1)
	mux.HandleFunc("/e/bad", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<video src="%s/file/a.mp4"></video>`, mediaURL)
	})
	mux.HandleFunc("/embed-good.html", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<script>var f="%s/hls/master.m3u8";</script>`, mediaURL)
	})
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<iframe src="%s/e/bad"></iframe><iframe src="%s/embed-good.html"></iframe>`, bURL, bURL)
	}))
	defer site.Close()
	s, err := resolveFromPage(context.Background(), site.URL+"/v/1", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.URL, "master.m3u8") {
		t.Fatalf("got %s", s.URL)
	}
}

func TestCheckStreamRejectsWebPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		fmt.Fprint(w, "<!DOCTYPE html><html></html>")
	}))
	defer srv.Close()
	s := &webStream{URL: srv.URL + "/file/a.mp4", Headers: map[string]string{}}
	err := checkStream(context.Background(), srv.URL+"/v", s)
	if err == nil || !strings.Contains(err.Error(), "browser") {
		t.Fatalf("got %v", err)
	}
}

func TestCheckStreamToleratesBusyServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) }))
	defer srv.Close()
	if err := checkStream(context.Background(), srv.URL+"/v", &webStream{URL: srv.URL + "/a.mp4", Headers: map[string]string{}}); err != nil {
		t.Fatalf("502 refused: %v", err)
	}
}

// A redirect to the CDN keeps the Referer the site's player sends (Go would put the redirecting
// URL there), both for the check and for the relay.
func TestRedirectKeepsReferer(t *testing.T) {
	const ref = "https://site.test/embed/1/"
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Referer() != ref {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(206)
		fmt.Fprint(w, "x")
	}))
	defer cdn.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, cdn.URL+"/file.mp4", 302)
	}))
	defer origin.Close()
	s := &webStream{URL: origin.URL + "/get_file/1/a.mp4", Headers: map[string]string{"Referer": ref}}
	if code, _, err := probeStream(context.Background(), s); err != nil || code != 206 {
		t.Fatalf("probe: %d %v", code, err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/webrelay/k", nil)
	req.SetPathValue("key", strings.TrimPrefix(relayFor(s), "/webrelay/"))
	serveRelay(rec, req)
	if rec.Code != 206 {
		t.Fatalf("relay: %d", rec.Code)
	}
}

func TestTxxxMirrorEmbed(t *testing.T) {
	if got := txxxEmbed("https://txxx.me/embed/21889503/?promo=1"); got != "https://txxx.com/embed/21889503/" {
		t.Fatal(got)
	}
	if got := txxxEmbed("https://other.test/embed/1"); got != "https://other.test/embed/1" {
		t.Fatal(got)
	}
}

func TestCleanYtErr(t *testing.T) {
	got := cleanYtErr("[ThisVid] some-id: This video is a private video uploaded by x. Only x's friends can watch. Use --cookies-from-browser or --cookies for the authentication.")
	if got != "this video is private" {
		t.Fatalf("got %q", got)
	}
	if got := cleanYtErr("Unsupported URL: https://a.test/v/1"); !strings.Contains(got, "can't read") {
		t.Fatalf("got %q", got)
	}
}
