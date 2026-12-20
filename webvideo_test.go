package main

import (
	"os"
	"strings"
	"testing"
)

func TestRankWebFullCutFirst(t *testing.T) {
	rs := rankWeb([]Result{
		{Title: "Sunset Beach Story Part 1 (preview)", Duration: 300, Page: "a"},
		{Title: "Another Thing Entirely", Duration: 900, Page: "b"},
		{Title: "Sunset Beach Story Part 1 Full HD", Duration: 2400, Page: "c"},
	})
	if rs[0].Page != "c" || rs[0].Short {
		t.Fatalf("full cut not first: %+v", rs)
	}
	var short bool
	for _, r := range rs {
		if r.Page == "a" {
			short = r.Short
		}
	}
	if !short {
		t.Fatal("the short copy is not marked")
	}
}

func TestClockAndCounts(t *testing.T) {
	if clockSecs("1:02:03") != 3723 || clockSecs("23:42") != 1422 {
		t.Fatal("clockSecs")
	}
	if countOf("12 878", "") != 12878 || countOf("1.9", "M") != 1900000 {
		t.Fatal("countOf")
	}
}

// Live pages saved from each site (not in the repo): set SWIFTTORR_WEBPAGES to their folder.
func TestWebParsersOnSavedPages(t *testing.T) {
	dir := os.Getenv("SWIFTTORR_WEBPAGES")
	if dir == "" {
		t.Skip("no saved pages")
	}
	files := map[string]string{"XVideos": "xvideos", "XNXX": "xnxx", "YouPorn": "youporn", "PornTrex": "porntrex", "TNAFlix": "tnaflix",
		"YouJizz": "youjizz", "SunPorno": "sunporno", "ZenPorn": "zenporn", "NoodleMagazine": "noodlemagazine", "ThisVid": "thisvid",
		"FreeusePorn": "freeuseporn2", "FPO": "fpo", "Fapality": "fapality", "PlayVids": "playvids2", "PornZog": "pornzog"}
	for _, s := range webSites {
		b, err := os.ReadFile(dir + "/" + files[s.name] + ".txt")
		if err != nil {
			t.Errorf("%s: %v", s.name, err)
			continue
		}
		rs := parseWebCards(s, string(b))
		var th, du, vi int
		for _, r := range rs {
			if r.Thumb != "" {
				th++
			}
			if r.Duration > 0 {
				du++
			}
			if r.Views > 0 {
				vi++
			}
		}
		ex := ""
		if len(rs) > 0 {
			ex = rs[0].Page
		}
		t.Logf("%-15s results=%3d thumbs=%3d durations=%3d views=%3d  %s", s.name, len(rs), th, du, vi, ex[:min(70, len(ex))])
		if len(rs) == 0 {
			t.Errorf("%s: no results", s.name)
		}
	}
	b, _ := os.ReadFile(dir + "/xhamster.txt")
	xh := parseXHamster(string(b))
	t.Logf("xHamster results=%d first=%s", len(xh), func() string {
		if len(xh) > 0 {
			return xh[0].Page + " thumb=" + strings.Repeat("y", min(1, len(xh[0].Thumb)))
		}
		return ""
	}())
}
