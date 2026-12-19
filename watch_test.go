package main

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func getWatch(m *Manager, id string) Watch {
	for _, w := range m.Watches() {
		if w.ID == id {
			return w
		}
	}
	return Watch{}
}

func TestWatchRetryThenNotify(t *testing.T) {
	m := newMgr(t)
	var calls atomic.Int32
	var gotType atomic.Value
	m.searchFn = func(o SearchOpts) ([]Result, map[string]string) {
		gotType.Store(o.Type)
		if calls.Add(1) < 2 {
			return nil, nil
		}
		return []Result{{Title: "The Odyssey 2026", Seeds: 5, Magnet: "magnet:?xt=urn:btih:27dafe2828036f091d63293dce0db0bb148c5172"}}, nil
	}
	var notes atomic.Int32
	m.OnNotify = func(a, b string) { notes.Add(1) }
	w, err := m.AddWatch("the odyssey", "video", 5, false)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first try", 5*time.Second, func() bool { return getWatch(m, w.ID).Tries == 1 })
	g := getWatch(m, w.ID)
	if g.Status != "watching" || g.NextRun <= g.LastRun {
		t.Fatalf("should keep watching with a future next run: %+v", g)
	}
	if gotType.Load() != "video" {
		t.Error("type not passed to search")
	}
	// retry now -> finds it; no auto download, so only a notification
	if err := m.RunWatchNow(w.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "found", 5*time.Second, func() bool { return getWatch(m, w.ID).Status == "found" })
	if notes.Load() != 1 || getWatch(m, w.ID).Found != 1 {
		t.Errorf("notes=%d %+v", notes.Load(), getWatch(m, w.ID))
	}
	if len(m.State().Torrents) != 0 {
		t.Error("nothing should be downloaded without the auto flag")
	}
}

func TestWatchAutoDownloadAndPersist(t *testing.T) {
	dir := t.TempDir()
	st := `{"settings":{"downloadDir":"` + filepath.ToSlash(filepath.Join(dir, "dl")) + `","maxActive":2,"listenPort":1,"seedAfter":true,"maxConns":50}}`
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(st), 0o644)
	m, err := NewManager(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	m.searchFn = func(o SearchOpts) ([]Result, map[string]string) {
		return []Result{
			{Title: "best", Seeds: 9, Magnet: "magnet:?xt=urn:btih:27dafe2828036f091d63293dce0db0bb148c5172&dn=best"},
			{Title: "other", Seeds: 1, Magnet: "magnet:?xt=urn:btih:b6d0745446fb127d45e5dfd5273e0c380ce2e6a9&dn=other"},
		}, nil
	}
	w, err := m.AddWatch("odyssey", "", 30, true)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "downloaded", 5*time.Second, func() bool { return getWatch(m, w.ID).Status == "downloaded" })
	if st := m.State(); len(st.Torrents) != 1 || st.Torrents[0].Hash != "27dafe2828036f091d63293dce0db0bb148c5172" {
		t.Fatalf("should add only the top result: %+v", st.Torrents)
	}
	m.Close()

	m2, err := NewManager(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if g := getWatch(m2, w.ID); g.Status != "downloaded" || g.Query != "odyssey" || !g.Auto {
		t.Fatalf("watch not persisted: %+v", g)
	}
	if err := m2.RemoveWatch(w.ID); err != nil || len(m2.Watches()) != 0 {
		t.Fatal("remove failed")
	}
}

func TestWatchValidation(t *testing.T) {
	m := newMgr(t)
	if _, err := m.AddWatch("   ", "", 10, false); err == nil {
		t.Error("empty query must be rejected")
	}
	w, err := m.AddWatch("x", "bogus", 0, false)
	if err != nil || w.EveryMin != 30 || w.Type != "" {
		t.Errorf("defaults: %+v %v", w, err)
	}
}
