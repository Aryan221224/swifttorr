package main

import (
	"context"
	"strings"
	"testing"
)

func TestMatchesAll(t *testing.T) {
	q := words("the odyssey")
	for _, ok := range []string{
		"The Odyssey (2026) [1080p] [BluRay] [5.1]",
		"The.Odyssey.2026.1080p.TELESYNC.HEVC.AAC2.0-SPLiCE",
		"the_odyssey-2026",
	} {
		if !matchesAll(ok, q) {
			t.Errorf("should match: %s", ok)
		}
	}
	for _, bad := range []string{"2001 A Space Odyssey (1968)", "Super Mario Odyssey [FitGirl Repack]", "The Iliad"} {
		if matchesAll(bad, q) {
			t.Errorf("should not match: %s", bad)
		}
	}
	if matchesAll("Theodyssey", words("the odyssey")) {
		t.Error("whole-word match expected")
	}
}

func TestCleanTitle(t *testing.T) {
	cases := map[string]string{
		"www.UIndex.org    -    The Odyssey (2026) 1080p WEBRip x265 10bit 5.1-LAMA": "The Odyssey (2026) 1080p WEBRip x265 10bit 5.1-LAMA",
		"The Odyssey (2026) [1080p] [BluRay] [5.1] [YTS.GG - YTS.BZ]":                "The Odyssey (2026) [1080p] [BluRay] [5.1]",
		"The Odyssey 2026 1080p BluRay HEVC x265 5.1 BONE.mkv":                       "The Odyssey 2026 1080p BluRay HEVC x265 5.1 BONE",
		"Plain title": "Plain title",
	}
	for in, want := range cases {
		if got := cleanTitle(in); got != want {
			t.Errorf("cleanTitle(%q)=%q want %q", in, got, want)
		}
	}
}

func TestTypeMaps(t *testing.T) {
	if normType(" Video ") != "video" || normType("games") != "" || normType("") != "" {
		t.Fatal("normType")
	}
	for _, ty := range []string{"audio", "video", "ebook", "software"} {
		if apibayCat[ty] == "" || len(knabenCat[ty]) == 0 {
			t.Errorf("missing category mapping for %s", ty)
		}
	}
	if apibayCat["software"] != "300" || apibayCat["audio"] != "100" || apibayCat["video"] != "200" {
		t.Error("apibay codes")
	}
}

func TestKnabenResult(t *testing.T) {
	r, ok := knabenResult(knabenHit{Title: "The Odyssey 2026 BONE", Hash: "b6d0745446fb127d45e5dfd5273e0c380ce2e6a9",
		Bytes: 4466765987, Seeders: 3416, Peers: 847, Date: "2026-11-07T11:47:00+00:00", Tracker: tpbName}, tpbName)
	if !ok || r.Hash != strings.ToUpper(r.Hash) || r.Seeds != 3416 || !strings.HasPrefix(r.Magnet, "magnet:?xt=urn:btih:B6D0") {
		t.Fatalf("bad result %+v ok=%v", r, ok)
	}
	if _, ok := knabenResult(knabenHit{Title: "no hash"}, "x"); ok {
		t.Error("hit without hash must be skipped")
	}
	// hash recovered from the magnet when the hash field is empty
	r, ok = knabenResult(knabenHit{Title: "x", Magnet: "magnet:?xt=urn:btih:27DAFE2828036F091D63293DCE0DB0BB148C5172&dn=x"}, "x")
	if !ok || r.Hash != "27DAFE2828036F091D63293DCE0DB0BB148C5172" {
		t.Errorf("magnet hash recovery: %+v", r)
	}
	if !isGame("PC / Games") || isGame("PC / Software") {
		t.Error("isGame")
	}
}

func TestTidy(t *testing.T) {
	if got := tidy("Homer - The Iliad &amp; Odyssey (15  translations)"); got != "Homer - The Iliad & Odyssey (15 translations)" {
		t.Errorf("got %q", got)
	}
	if got := tidy(`Magic the Gathering Novel\'s`); got != "Magic the Gathering Novel's" {
		t.Errorf("got %q", got)
	}
}

func TestCatDenied(t *testing.T) {
	cases := []struct {
		typ, cat string
		denied   bool
	}{
		{"ebook", "Books / EBooks", false}, {"ebook", "TV / HD", true}, {"ebook", "Other / Misc", false},
		{"audio", "Audio / Lossless", false}, {"audio", "Movies / HD", true},
		{"software", "PC / Software", false}, {"software", "PC / Games", true},
		{"video", "Movies / HD", false}, {"video", "Audio", true}, {"", "anything", false},
	}
	for _, c := range cases {
		if got := catDenied(c.typ, c.cat); got != c.denied {
			t.Errorf("catDenied(%q,%q)=%v want %v", c.typ, c.cat, got, c.denied)
		}
	}
}

func TestIsVideo(t *testing.T) {
	cases := []struct {
		r    Result
		typ  string
		want bool
	}{
		{Result{Title: "anything", Source: tpbName}, "video", true},
		{Result{Title: "Interstellar 2014 1080p BluRay x265", Source: tpbName}, "", true},
		{Result{Title: "Show S02E05 HDTV"}, "", true},
		{Result{Title: "Interstellar OST", Source: tpbName, Category: "Audio"}, "", false},
		{Result{Title: "Interstellar 1080p", Category: "Books/EBooks"}, "", false},
		{Result{Title: "Some film", Category: "Movies/HD"}, "", true},
		{Result{Title: "Some film", Source: "yts"}, "", true},
		{Result{Title: "Photoshop 2024", Source: tpbName, Category: "Applications"}, "", false},
		{Result{Title: "The Odyssey (Fagles) epub"}, "", false},
	}
	for _, c := range cases {
		if got := isVideo(c.r, c.typ); got != c.want {
			t.Errorf("isVideo(%q cat=%q typ=%q) = %v, want %v", c.r.Title, c.r.Category, c.typ, got, c.want)
		}
	}
	if tpbCategory("207") != "Video" || tpbCategory("101") != "Audio" || tpbCategory("601") != "" {
		t.Error("tpbCategory mapping wrong")
	}
}

// Safe search on hides what the indexes file as adult (and counts it); off shows everything.
func TestSafeSearch(t *testing.T) {
	saved, savedWeb := coreProviders, webProvidersFn
	defer func() { coreProviders, webProvidersFn = saved, savedWeb }()
	webProvidersFn = func() []provider { return nil }
	coreProviders = []provider{{"apibay", func(_ context.Context, o SearchOpts) ([]Result, error) {
		return []Result{
			{Title: "Film 2024 1080p", Hash: "A1", Seeds: 9, Source: tpbName, Category: "Video"},
			{Title: "Film 2024 1080p clip", Hash: "A2", Seeds: 5, Source: tpbName, Category: "Video (adult)", Adult: true},
			{Title: "Film 2024 pack", Hash: "A3", Seeds: 3, Source: "x", Category: "XXX", Adult: true},
		}, nil
	}}}
	on, _, hidden := SearchCount(SearchOpts{Query: "film 2024"})
	if len(on) != 1 || hidden != 2 || on[0].Hash != "A1" {
		t.Fatalf("safe search on: %d results, %d hidden", len(on), hidden)
	}
	off, _, hidden := SearchCount(SearchOpts{Query: "film 2024", Unsafe: true})
	if len(off) != 3 || hidden != 0 {
		t.Fatalf("safe search off: %d results, %d hidden", len(off), hidden)
	}
	for _, x := range off {
		if x.Hash == "A2" && !x.Video {
			t.Fatal("adult video result should be playable")
		}
	}
	if !adultCatRe.MatchString("XXX") || adultCatRe.MatchString("Movies") || tpbCategory("505") != "Video (adult)" {
		t.Fatal("category mapping")
	}
}
