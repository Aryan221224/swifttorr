package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// Watch is a saved search that is retried on an interval until something turns up
// (optionally adding the best match automatically), like TorrDroid's Search tab.
type Watch struct {
	ID       string `json:"id"`
	Query    string `json:"query"`
	Type     string `json:"type"`     // "", audio, video, ebook, software
	EveryMin int    `json:"everyMin"` // retry interval in minutes
	Auto     bool   `json:"auto"`     // download if available
	Created  int64  `json:"created"`
	LastRun  int64  `json:"lastRun"`
	NextRun  int64  `json:"nextRun"`
	Tries    int    `json:"tries"`
	Status   string `json:"status"` // watching | found | downloaded
	Found    int    `json:"found"`
	Top      string `json:"top,omitempty"`
	Err      string `json:"err,omitempty"`
	running  bool
}

const maxWatches = 25

func (m *Manager) Watches() []Watch {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Watch, 0, len(m.watches))
	for _, w := range m.watches {
		out = append(out, *w)
	}
	return out
}

func (m *Manager) AddWatch(query, typ string, everyMin int, auto bool) (Watch, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return Watch{}, fmt.Errorf("enter something to search for")
	}
	if len(query) > 200 {
		return Watch{}, fmt.Errorf("query too long")
	}
	if everyMin <= 0 {
		everyMin = 30
	}
	if everyMin > 7*24*60 {
		everyMin = 7 * 24 * 60
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	w := &Watch{ID: hex.EncodeToString(b[:]), Query: query, Type: normType(typ), EveryMin: everyMin, Auto: auto,
		Created: time.Now().Unix(), Status: "watching", NextRun: time.Now().Unix()}
	m.mu.Lock()
	if len(m.watches) >= maxWatches {
		m.mu.Unlock()
		return Watch{}, fmt.Errorf("too many watched searches (max %d)", maxWatches)
	}
	m.watches = append(m.watches, w)
	m.saveLocked()
	m.mu.Unlock()
	go m.runWatch(w.ID)
	return *w, nil
}

func (m *Manager) RemoveWatch(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, w := range m.watches {
		if w.ID == id {
			m.watches = append(m.watches[:i], m.watches[i+1:]...)
			m.saveLocked()
			return nil
		}
	}
	return fmt.Errorf("no such watch")
}

// RunWatchNow retries a watch immediately (and re-arms a finished one).
func (m *Manager) RunWatchNow(id string) error {
	m.mu.Lock()
	var found bool
	for _, w := range m.watches {
		if w.ID == id {
			found = true
			if w.Status != "watching" {
				w.Status, w.Found, w.Top = "watching", 0, ""
			}
		}
	}
	m.mu.Unlock()
	if !found {
		return fmt.Errorf("no such watch")
	}
	go m.runWatch(id)
	return nil
}

func (m *Manager) watchLoop() {
	tk := time.NewTicker(15 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-m.stopTick:
			return
		case <-tk.C:
		}
		now := time.Now().Unix()
		var due []string
		m.mu.Lock()
		for _, w := range m.watches {
			if w.Status == "watching" && !w.running && w.NextRun <= now {
				due = append(due, w.ID)
			}
		}
		m.mu.Unlock()
		for _, id := range due {
			go m.runWatch(id)
		}
	}
}

func (m *Manager) runWatch(id string) {
	m.mu.Lock()
	var w *Watch
	for _, x := range m.watches {
		if x.ID == id {
			w = x
		}
	}
	if w == nil || w.running {
		m.mu.Unlock()
		return
	}
	w.running = true
	query, typ, auto := w.Query, w.Type, w.Auto
	m.mu.Unlock()

	search := m.searchFn
	if search == nil {
		search = Search
	}
	res, errs := search(SearchOpts{Query: query, Type: typ, Unsafe: m.safeSearchOff()})

	var notifyT, notifyB string
	var add *Result
	m.mu.Lock()
	now := time.Now().Unix()
	w.running = false
	w.LastRun = now
	w.Tries++
	w.Err = ""
	if len(res) > 0 {
		w.Found = len(res)
		w.Top = res[0].Title
		if auto && (res[0].Magnet != "" || res[0].TorrentURL != "") {
			r := res[0]
			add = &r
		} else {
			w.Status = "found"
			notifyT, notifyB = "Search result available", fmt.Sprintf("%d result(s) for \"%s\"", len(res), query)
		}
	} else {
		w.NextRun = now + int64(w.EveryMin)*60
		if len(errs) > 0 {
			var parts []string
			for k, v := range errs {
				parts = append(parts, k+": "+v)
			}
			w.Err = "Search source unreachable (" + strings.Join(parts, "; ") + ")"
		}
	}
	m.saveLocked()
	m.mu.Unlock()

	if add != nil {
		var err error
		if add.Magnet != "" {
			_, err = m.AddMagnet(add.Magnet)
		} else {
			_, err = m.AddURL(add.TorrentURL)
		}
		m.mu.Lock()
		if err != nil {
			w.Err = "Could not add: " + err.Error()
			w.NextRun = time.Now().Unix() + int64(w.EveryMin)*60
		} else {
			w.Status = "downloaded"
			notifyT, notifyB = "Download started", add.Title
		}
		m.saveLocked()
		m.mu.Unlock()
	}
	if notifyT != "" && m.OnNotify != nil {
		m.OnNotify(notifyT, notifyB)
	}
}
