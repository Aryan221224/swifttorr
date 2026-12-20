package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLibrarySaveResumeAndHistory(t *testing.T) {
	m := newMgr(t)
	mag := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Film"
	e, err := m.SaveToLibrary(LibEntry{Title: "Film (2024) 2160p", URI: mag, Size: 5 << 30})
	if err != nil || !e.Saved || e.Hash != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("save: %+v %v", e, err)
	}
	if _, err := m.SaveToLibrary(LibEntry{Title: "x", URI: "file:///etc/passwd"}); err == nil {
		t.Fatal("accepted a non-torrent link")
	}
	if again, _ := m.SaveToLibrary(LibEntry{Title: "Film", URI: mag}); again.ID != e.ID || len(m.Library()) != 1 {
		t.Fatal("saving twice made a duplicate")
	}
	m.RecordPlayback(e.Hash, 3_600_000, 9_000_000)
	if got := m.ResumeAt(e.Hash); got != 3_600_000 {
		t.Fatalf("resume at %d", got)
	}
	m.RecordPlayback(e.Hash, 8_900_000, 9_000_000) // watched to the end: starts over next time
	if got := m.ResumeAt(e.Hash); got != 0 {
		t.Fatalf("finished title resumes at %d", got)
	}
	m.RecordPlayback(e.Hash, 600_000, 9_000_000)
	m.RemoveFromLibrary(e.ID, true) // clear Continue watching: the saved title stays
	if l := m.Library(); len(l) != 1 || l[0].PosMs != 0 {
		t.Fatalf("clear progress: %+v", l)
	}
	m.RemoveFromLibrary(e.ID, false)
	if len(m.Library()) != 0 {
		t.Fatal("remove failed")
	}
	// survives a restart
	m.SaveToLibrary(LibEntry{Title: "Kept", URI: mag})
	b, err := os.ReadFile(filepath.Join(m.cfgDir, "state.json"))
	var st persisted
	if err != nil || json.Unmarshal(b, &st) != nil || len(st.Library) != 1 || st.Library[0].Title != "Kept" {
		t.Fatalf("library not persisted: %v %+v", err, st.Library)
	}
}
