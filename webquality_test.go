package main

import "testing"

const ytJSON = `{"title":"t","duration":600,"format_id":"mp4-480","url":"https://cdn.test/480.mp4","height":480,
"http_headers":{"Referer":"https://site.test/v/1","User-Agent":"UA"},
"formats":[
 {"format_id":"mp4-240","url":"https://cdn.test/240.mp4","protocol":"https","height":240,"vcodec":"avc1","acodec":"mp4a"},
 {"format_id":"mp4-480","url":"https://cdn.test/480.mp4","protocol":"https","height":480,"vcodec":"avc1","acodec":"mp4a"},
 {"format_id":"hls-720","url":"https://cdn.test/hls-720.m3u8","manifest_url":"https://cdn.test/master.m3u8","protocol":"m3u8_native","height":720,"vcodec":"avc1","acodec":"mp4a"},
 {"format_id":"hls-1080","url":"https://cdn.test/hls-1080.m3u8","manifest_url":"https://cdn.test/master.m3u8","protocol":"m3u8_native","height":1080,"vcodec":"avc1","acodec":"none"}
]}`

func TestParseYtInfoQualities(t *testing.T) {
	s, err := parseYtInfo([]byte(ytJSON))
	if err != nil {
		t.Fatal(err)
	}
	if s.URL != "https://cdn.test/master.m3u8" {
		t.Fatalf("default stream %s, want the adaptive playlist", s.URL)
	}
	var labels []string
	for _, q := range s.Quals {
		labels = append(labels, q.Label)
	}
	// 1080 is video-only (no sound): not choosable on its own; Auto carries it
	want := []string{"Auto", "720p", "480p", "240p"}
	if len(labels) != len(want) {
		t.Fatalf("qualities %v, want %v", labels, want)
	}
	for i := range want {
		if labels[i] != want[i] {
			t.Fatalf("qualities %v, want %v", labels, want)
		}
	}
}

func TestPickQuality(t *testing.T) {
	s, _ := parseYtInfo([]byte(ytJSON))
	s.Headers = map[string]string{"Referer": "https://fixed.test/embed/1", "User-Agent": "UA"}
	cases := map[string]string{"auto": "https://cdn.test/master.m3u8", "": "https://cdn.test/master.m3u8",
		"720": "https://cdn.test/hls-720.m3u8", "1080": "https://cdn.test/hls-720.m3u8", "480": "https://cdn.test/480.mp4",
		"360": "https://cdn.test/240.mp4", "144": "https://cdn.test/240.mp4"}
	for q, want := range cases {
		if got := s.pick(q); got.URL != want {
			t.Errorf("pick(%q) = %s, want %s", q, got.URL, want)
		}
	}
	// a page with files only: Auto is the biggest
	p := &webStream{URL: "a", Quals: pageQualities([]candidate{{url: "https://c/720.mp4", height: 720}, {url: "https://c/480.mp4", height: 480}}, func(string) string { return "" })}
	if got := p.pick("auto"); got.URL != "https://c/720.mp4" || got.Height != 720 {
		t.Fatalf("auto on files: %+v", got)
	}
	if ytFormatFor("720") != "b[height<=720]/b" || ytFormatFor("auto") != ytFormat {
		t.Fatal("download format")
	}
}
