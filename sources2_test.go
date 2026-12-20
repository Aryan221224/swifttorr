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
