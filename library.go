package main

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
)

// LibEntry is a title in the user's own library: something saved from search to stream later
// (Saved), and/or something played before, with where playback stopped (Continue watching).
// Nothing here is downloaded: playing an entry streams it like Play in search.
type LibEntry struct {
	ID         string `json:"id"`
	Hash       string `json:"hash,omitempty"`
	Title      string `json:"title"`
	URI        string `json:"uri"` // magnet or .torrent URL
	Size       int64  `json:"size,omitempty"`
	Source     string `json:"source,omitempty"`
	Saved      bool   `json:"saved"`
	Added      int64  `json:"added"`
	PosMs      int64  `json:"posMs,omitempty"`
	LenMs      int64  `json:"lenMs,omitempty"`
	LastPlayed int64  `json:"lastPlayed,omitempty"`
}

const (
	maxLibrary = 500
	maxHistory = 30 // played-but-not-saved entries kept for Continue watching
)

// hashOfURI returns the info-hash of a magnet link ("" for a .torrent URL).
func hashOfURI(uri string) string {
	if spec, err := torrent.TorrentSpecFromMagnetUri(strings.TrimSpace(uri)); err == nil {
		return spec.InfoHash.HexString()
	}
	return ""
}

func libID(hash, uri string) string {
	if hash != "" {
		return hash
	}
	s := sha1.Sum([]byte(strings.TrimSpace(uri)))
	return hex.EncodeToString(s[:10])
}

// Library returns the entries, most recent first.
func (m *Manager) Library() []LibEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]LibEntry, 0, len(m.library))
	for _, e := range m.library {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		return max(out[i].LastPlayed, out[i].Added) > max(out[j].LastPlayed, out[j].Added)
	})
	return out
}

func (m *Manager) libFind(id, hash string) *LibEntry {
	for _, e := range m.library {
		if (id != "" && e.ID == id) || (hash != "" && e.Hash == hash) {
			return e
		}
	}
	return nil
}

// SaveToLibrary adds a title to the library (or marks a played one as saved).
func (m *Manager) SaveToLibrary(e LibEntry) (LibEntry, error) {
	e.URI, e.Title = strings.TrimSpace(e.URI), strings.TrimSpace(e.Title)
	if !strings.HasPrefix(e.URI, "magnet:") && !strings.HasPrefix(e.URI, "http://") && !strings.HasPrefix(e.URI, "https://") {
		return LibEntry{}, errors.New("not a magnet link or torrent URL")
	}
	if e.Title == "" || len(e.Title) > 400 || len(e.URI) > 8000 {
		return LibEntry{}, errors.New("bad title or link")
	}
	if e.Hash == "" {
		e.Hash = hashOfURI(e.URI)
	}
	e.ID = libID(e.Hash, e.URI)
	m.mu.Lock()
	defer m.mu.Unlock()
	if old := m.libFind(e.ID, e.Hash); old != nil {
		old.Saved = true
		if old.Title == old.Hash || old.Title == "" {
			old.Title = e.Title
		}
		if old.Size == 0 {
			old.Size = e.Size
		}
		m.saveLocked()
		return *old, nil
	}
	if len(m.library) >= maxLibrary {
		return LibEntry{}, errors.New("your library is full (500 titles)")
	}
	e.Saved, e.Added, e.PosMs, e.LenMs, e.LastPlayed = true, time.Now().Unix(), 0, 0, 0
	m.library = append(m.library, &e)
	m.saveLocked()
	return e, nil
}

// RemoveFromLibrary removes a saved title; with onlyProgress it just clears "Continue watching"
// (an entry that was never saved goes away completely).
func (m *Manager) RemoveFromLibrary(id string, onlyProgress bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, e := range m.library {
		if e.ID != id {
			continue
		}
		if onlyProgress && e.Saved {
			e.PosMs, e.LastPlayed = 0, 0
		} else {
			m.library = append(m.library[:i], m.library[i+1:]...)
		}
		m.saveLocked()
		return
	}
}

// ResumeAt is where playback of hash should start (0 = beginning). Nearly finished titles
// start over.
func (m *Manager) ResumeAt(hash string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.libFind("", hash); e != nil && e.PosMs > 30_000 && (e.LenMs == 0 || e.PosMs < e.LenMs*95/100) {
		return e.PosMs
	}
	return 0
}

// RecordPlayback stores how far a title was watched. Titles played from search that aren't in
// the library are kept as Continue watching history (the most recent few).
func (m *Manager) RecordPlayback(hash string, posMs, lenMs int64) {
	if hash == "" || lenMs <= 0 || privateMode.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.libFind("", hash)
	if e == nil {
		it, ok := m.items[hash]
		if !ok || posMs < 30_000 { // don't remember a quick peek
			return
		}
		e = &LibEntry{ID: hash, Hash: hash, Title: it.Name, URI: m.magnetOf(it), Added: time.Now().Unix()}
		if it.t.Info() != nil {
			e.Title, e.Size = it.t.Name(), it.t.Length()
		}
		m.library = append(m.library, e)
		m.trimHistoryLocked()
	}
	if posMs >= lenMs*95/100 { // finished
		posMs = 0
	}
	e.PosMs, e.LenMs, e.LastPlayed = posMs, lenMs, time.Now().Unix()
	m.saveLocked()
}

func (m *Manager) trimHistoryLocked() {
	var hist []*LibEntry
	for _, e := range m.library {
		if !e.Saved {
			hist = append(hist, e)
		}
	}
	if len(hist) <= maxHistory {
		return
	}
	sort.Slice(hist, func(i, j int) bool { return hist[i].LastPlayed < hist[j].LastPlayed })
	drop := map[*LibEntry]bool{}
	for _, e := range hist[:len(hist)-maxHistory] {
		drop[e] = true
	}
	keep := m.library[:0]
	for _, e := range m.library {
		if !drop[e] {
			keep = append(keep, e)
		}
	}
	m.library = keep
}
