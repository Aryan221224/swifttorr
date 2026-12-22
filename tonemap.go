package main

import (
	"math"
	"regexp"
)

// thumb is one preview frame: BGRA pixels, top-down.
type thumb struct {
	w, h int
	pix  []byte
}

// ---- HDR tone mapping (PQ / BT.2020 -> SDR / BT.709) ----

var hdrTitleRe = regexp.MustCompile(`(?i)\b(hdr|hdr10\+?|dv|dovi|dolby[ ._-]?vision)\b`)

var pqLUT = func() (t [256]float64) {
	const m1, m2, c1, c2, c3 = 0.1593017578125, 78.84375, 0.8359375, 18.8515625, 18.6875
	for i := range t {
		e := math.Pow(float64(i)/255, 1/m2)
		l := math.Pow(max(e-c1, 0)/(c2-c3*e), 1/m1) * 10000 // nits
		t[i] = l / 203                                      // 1.0 = SDR reference white
	}
	return
}()

func srgbEncode(v float64) byte {
	v = min(max(v, 0), 1)
	if v <= 0.0031308 {
		v *= 12.92
	} else {
		v = 1.055*math.Pow(v, 1/2.4) - 0.055
	}
	return byte(v*255 + 0.5)
}

// toneMap converts a frame decoded from PQ-encoded BT.2020 video to SDR in place.
func toneMap(t *thumb) {
	const white = 1000.0 / 203 // highlights up to ~1000 nits roll off smoothly
	tm := func(x float64) float64 { return x * (1 + x/(white*white)) / (1 + x) }
	for i := 0; i+3 < len(t.pix); i += 4 {
		b, g, r := pqLUT[t.pix[i]], pqLUT[t.pix[i+1]], pqLUT[t.pix[i+2]]
		r2 := 1.6605*r - 0.5876*g - 0.0728*b
		g2 := -0.1246*r + 1.1329*g - 0.0083*b
		b2 := -0.0182*r - 0.1006*g + 1.1187*b
		t.pix[i], t.pix[i+1], t.pix[i+2] = srgbEncode(tm(max(b2, 0))), srgbEncode(tm(max(g2, 0))), srgbEncode(tm(max(r2, 0)))
	}
}
