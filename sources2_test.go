package main

import (
	"os"
	"testing"
)

// The parsers are checked against real pages saved from each site.
func TestSourceParsers(t *testing.T) {
	b, _ := os.ReadFile("testdata/bitsearch.html")
	bs := parseBitSearch(string(b))
	if len(bs) != 20 || bs[0].Hash != "89599BF4DC369A3A8ECA26411C5CCF922D78B486" || bs[0].Seeds != 1064 || bs[0].Size < 2<<30 || bs[0].Category != "Movies" {
		t.Fatalf("bitsearch: %d results, first %+v", len(bs), bs[0])
	}
	adult := 0
	for _, r := range bs {
		if r.Adult {
			adult++
		}
	}
	if adult == 0 {
		t.Fatal("bitsearch: adult category not flagged")
	}
	b, _ = os.ReadFile("testdata/rutor.html")
	ru := parseRutor(string(b))
	if len(ru) < 90 || len(ru[0].Hash) != 40 || ru[0].Size < 1<<30 || ru[0].Seeds == 0 {
		t.Fatalf("rutor: %d results, first %+v", len(ru), ru[0])
	}
	b, _ = os.ReadFile("testdata/tokyotosho.xml")
	tt, err := parseTokyoTosho(b)
	if err != nil || len(tt) < 30 || len(tt[0].Hash) != 40 || tt[0].Size == 0 {
		t.Fatalf("tokyotosho: %v %d", err, len(tt))
	}
	if hashFromMagnet("magnet:?xt=urn:btih:YGVBDS5CKXUXIVV6CF3HLZXZZV52NK4V") != "C1AA11CBA255E97456BE117675E6F9CD7BA6AB95" {
		t.Fatal("base32 info-hash not converted")
	}
	t.Logf("bitsearch %d (adult %d), rutor %d, tokyotosho %d", len(bs), adult, len(ru), len(tt))
}

func TestAdultSourceParsers(t *testing.T) {
	b, err := os.ReadFile("testdata/xxxclub.html")
	if err != nil {
		t.Fatal(err)
	}
	xc := parseXXXClub(string(b))
	if len(xc) != 2 {
		t.Fatalf("xxxclub: %d results, want 2 (decoy link must be skipped)", len(xc))
	}
	x := xc[0]
	if x.Hash != "46BF749BCB79D72059C8E7290ADC9FA6D8FEF0B2" || x.Title != "Sample Pack - 2022-2024 - 47 videos" ||
		!x.Adult || x.Category != "XXX · Pack" || x.Seeds != 21 || x.Leech != 235 || x.Size < 139<<30 || x.Date == 0 {
		t.Fatalf("xxxclub row parsed wrong: %+v", x)
	}
	b, err = os.ReadFile("testdata/kat.html")
	if err != nil {
		t.Fatal(err)
	}
	k := parseKat(string(b))
	if len(k) != 2 {
		t.Fatalf("kat: %d rows, want 2", len(k))
	}
	if k[0].path != "/sample-clip-2024-720p-t6781212.html" || k[0].r.Title != "Sample Clip 2024 720p" || !k[0].r.Adult ||
		k[0].r.Category != "XXX · Video" || k[0].r.Seeds != 18 || k[0].r.Leech != 33 || k[0].r.Size == 0 {
		t.Fatalf("kat row 0 parsed wrong: %+v", k[0])
	}
	if k[1].r.Adult || k[1].r.Category != "Movies" || k[1].r.Seeds != 250 {
		t.Fatalf("kat row 1 parsed wrong: %+v", k[1])
	}
	if m := reKatMag.FindStringSubmatch(`<a href="magnet:?xt=urn:btih:0F05B2385AED4A796DA5B488A02B33A919D9B1F3&dn=x">`); m == nil || m[1] != "0F05B2385AED4A796DA5B488A02B33A919D9B1F3" {
		t.Fatal("kat magnet not found")
	}
}
