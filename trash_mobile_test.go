//go:build mobile

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrashRoundTrip(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a film.mp4")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(f, []byte("one"), 0o644))
	must(recyclePath(f))
	if fileExists(f) || len(listTrash(dir)) != 1 {
		t.Fatal("not in the bin")
	}
	if es, _ := listFolder(dir, nil, false); len(es) != 0 {
		t.Fatal("the bin shows in the folder")
	}
	must(os.WriteFile(f, []byte("two"), 0o644)) // something new has the name: restoring keeps both
	must(trashAction(dir, "restore", listTrash(dir)[0].ID))
	if b, _ := os.ReadFile(filepath.Join(dir, "a film (2).mp4")); string(b) != "one" {
		t.Fatal("not restored beside the new file")
	}
	if b, _ := os.ReadFile(f); string(b) != "two" {
		t.Fatal("the new file was replaced")
	}
	for _, id := range []string{"..", "../..", "x/y", ""} {
		if trashAction(dir, "delete", id) == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	must(recyclePath(f))
	must(trashAction(dir, "delete", listTrash(dir)[0].ID))
	if len(listTrash(dir)) != 0 {
		t.Fatal("not deleted")
	}
}

func TestInsideDownloads(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "Show/Season 1"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "Show/Season 1/e1.mkv"), nil, 0o644)
	_ = os.MkdirAll(filepath.Join(dir, ".trash"), 0o755)
	_ = os.Symlink("/", filepath.Join(dir, "Show", "root"))
	if p, err := insideDownloads(dir, "Show/Season 1/e1.mkv"); err != nil || p != filepath.Join(dir, "Show/Season 1/e1.mkv") {
		t.Fatal(p, err)
	}
	for _, bad := range []string{"", "..", "Show/../..", ".trash", "Show/root/etc", "Show//Season 1"} {
		if _, err := insideDownloads(dir, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
