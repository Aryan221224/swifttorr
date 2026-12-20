package main

import (
	"os"
	"sync/atomic"
)

// Private mode: while it is on, SwiftTorr keeps nothing about what is searched or watched.
//   - no watch history or resume positions (RecordPlayback)
//   - timeline-peek frames stay in memory, never on disk
//   - a stream's torrent and cache are removed 15 s after the player closes (not 4 min)
//   - the player's title bar / taskbar and notifications don't show titles
//   - the UI doesn't save recent searches and marks the window as private
//
// Downloads and library bookmarks the user makes on purpose are still kept.
var privateMode atomic.Bool

// ClearHistory forgets what was watched: Continue-watching entries and positions, and the saved
// timeline-peek frames. Bookmarked titles stay in the library (without positions).
func (m *Manager) ClearHistory() {
	m.mu.Lock()
	kept := m.library[:0]
	for _, e := range m.library {
		if e.Saved {
			e.PosMs, e.LenMs, e.LastPlayed = 0, 0, 0
			kept = append(kept, e)
		}
	}
	m.library = kept
	m.saveLocked()
	m.mu.Unlock()
	if peekCacheDir != "" {
		_ = os.RemoveAll(peekCacheDir)
	}
}
