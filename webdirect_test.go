package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A plain web video whose link ends in .php is saved as Title [Source].mp4 with the stream's
// headers; a web page in its place is refused.
func TestDirectDownload(t *testing.T) {
	data := strings.Repeat("v", 300<<10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Referer() != "https://site.test/v/1" {
			w.WriteHeader(403)
			return
		}
		if strings.Contains(r.URL.Path, "page") {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<html>")
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		fmt.Fprint(w, data)
	}))
	defer srv.Close()
	dir := t.TempDir()
	d := &WebDownload{Title: "My video", Source: "Site"}
	s := &webStream{URL: srv.URL + "/get_file.php?id=1", Headers: map[string]string{"Referer": "https://site.test/v/1"}}
	path := filepath.Join(dir, "My video [Site].mp4")
	if err := directDownload(context.Background(), d, s, path); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || len(b) != len(data) || d.Path != path || d.Progress != 1 {
		t.Fatalf("file %d bytes err %v path %q progress %v", len(b), err, d.Path, d.Progress)
	}
	s.URL = srv.URL + "/page.php"
	if err := directDownload(context.Background(), d, s, filepath.Join(dir, "x.mp4")); err == nil {
		t.Fatal("a web page was saved as a video")
	}
	if fileExists(filepath.Join(dir, "x.mp4.part")) || fileExists(filepath.Join(dir, "x.mp4")) {
		t.Fatal("leftover file")
	}
}
