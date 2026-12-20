package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFolderListAndEdit(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "clip.mp4"), make([]byte, 1000), 0o644))
	must(os.MkdirAll(filepath.Join(dir, "Film", "Sub"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "Film", "small.mkv"), make([]byte, 10), 0o644))
	must(os.WriteFile(filepath.Join(dir, "Film", "Sub", "big.mkv"), make([]byte, 5000), 0o644))
	must(os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644))
	must(os.MkdirAll(filepath.Join(dir, ".swifttorr-stream"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "partial.mp4.part"), []byte("x"), 0o644))

	es, err := listFolder(dir, map[string]bool{"Film": true}, true)
	must(err)
	got := map[string]FolderEntry{}
	for _, e := range es {
		got[e.Name] = e
	}
	if _, ok := got[".swifttorr-stream"]; ok {
		t.Fatal("hidden stream cache listed")
	}
	if f := got["Film"]; !f.Dir || f.Size != 5010 || f.Files != 2 || !f.Video || !f.InUse {
		t.Fatalf("folder entry %+v", f)
	}
	if c := got["clip.mp4"]; c.Dir || c.Size != 1000 || !c.Video || c.InUse {
		t.Fatalf("file entry %+v", c)
	}
	if n := got["notes.txt"]; n.Video {
		t.Fatal("text file marked video")
	}
	if p := got["partial.mp4.part"]; !p.InUse || p.Video {
		t.Fatalf("partial download %+v", p)
	}
	if v, _ := bestVideo(filepath.Join(dir, "Film")); filepath.Base(v) != "big.mkv" {
		t.Fatalf("best video %q", v)
	}

	for _, bad := range []string{"", ".", "..", "../x", `..\x`, "a/b", `a\b`, "C:x", "nope"} {
		if _, err := folderChild(dir, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	must(renameInFolder(dir, "clip.mp4", "Clip renamed.mp4"))
	if _, err := os.Stat(filepath.Join(dir, "Clip renamed.mp4")); err != nil {
		t.Fatal("not renamed")
	}
	if err := renameInFolder(dir, "notes.txt", "Clip renamed.mp4"); err == nil {
		t.Fatal("rename over an existing item")
	}
	if err := renameInFolder(dir, "notes.txt", "../escape.txt"); err == nil {
		t.Fatal("rename out of the folder")
	}
	if err := renameInFolder(dir, "notes.txt", "a:b.txt"); err == nil {
		t.Fatal("bad characters accepted")
	}
}
