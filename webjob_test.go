package main

import (
	"strings"
	"testing"
)

// A web video with several qualities gives the player a Quality menu: the current one marked,
// and each pick builds the job for that quality.
func TestWebJobQualityMenu(t *testing.T) {
	full, err := parseYtInfo([]byte(ytJSON))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{port: 7676, token: "tok"}
	job, h := s.webJob(full, "480", "T")
	if got := strings.Join(job.quals, ","); got != "Auto,720p,480p,240p" {
		t.Fatalf("menu %s", got)
	}
	if job.quals[job.qualCur] != "480p" || h != 480 || !strings.HasPrefix(job.url, "http://127.0.0.1:7676/webrelay/") {
		t.Fatalf("480: cur %d url %s", job.qualCur, job.url)
	}
	auto, err := job.switchQual(0)
	if err != nil || auto.url != "https://cdn.test/master.m3u8" || auto.quals[auto.qualCur] != "Auto" || auto.switchQual == nil {
		t.Fatalf("switch to Auto: %+v %v", auto, err)
	}
	if _, err := job.switchQual(9); err == nil {
		t.Fatal("out of range accepted")
	}
	one := &webStream{URL: "https://cdn.test/a.m3u8", Quals: []webQuality{{Auto: true, Label: "Auto", URL: "https://cdn.test/a.m3u8"}}}
	if j, _ := s.webJob(one, "auto", "T"); j.quals != nil || j.switchQual != nil {
		t.Fatal("a single quality got a menu")
	}
}
