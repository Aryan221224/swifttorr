package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"golang.org/x/time/rate"
)

// tuneClient, when set, changes the torrent client's settings further (Android).
var tuneClient func(*torrent.ClientConfig)

// applyTuning sets the connection / pipeline / hashing parameters for fast downloads.
func applyTuning(cfg *torrent.ClientConfig, maxConns int) {
	cfg.EstablishedConnsPerTorrent = maxConns
	cfg.HalfOpenConnsPerTorrent = 50
	cfg.TotalHalfOpenConns = 200
	cfg.DialRateLimiter = rate.NewLimiter(50, 50) // library default is 10 dials/s: slow swarm ramp-up
	cfg.NominalDialTimeout = 10 * time.Second     // give up on dead peers sooner, freeing dial slots
	cfg.TorrentPeersHighWater = 1500
	cfg.TorrentPeersLowWater = 150
	cfg.MaxUnverifiedBytes = 256 << 20
	cfg.PieceHashersPerTorrent = min(max(runtime.NumCPU(), 2), 6)
	if mobileBuild { // phones: less memory and fewer half-open connections
		cfg.HalfOpenConnsPerTorrent = 25
		cfg.TotalHalfOpenConns = 50
		cfg.DialRateLimiter = rate.NewLimiter(20, 20)
		cfg.TorrentPeersHighWater = 1000
		cfg.TorrentPeersLowWater = 100
		cfg.MaxUnverifiedBytes = 64 << 20
		cfg.PieceHashersPerTorrent = min(max(runtime.NumCPU()/2, 2), 4)
	}
}

// streamConns is how many peers a torrent being played may have.
func streamConns(perTorrent int) int {
	if mobileBuild { // more would choke a phone's radio or VPN rather than add speed
		return max(perTorrent, 90)
	}
	return max(perTorrent*2, 200)
}

const trackerListURL = "https://ngosang.github.io/trackerslist/trackers_best.txt"

// parseTrackers extracts announce URLs from a plain-text tracker list.
func parseTrackers(b []byte) []string {
	var out []string
	seen := map[string]bool{}
	for _, ln := range strings.Split(string(b), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || seen[ln] {
			continue
		}
		if strings.HasPrefix(ln, "udp://") || strings.HasPrefix(ln, "http://") || strings.HasPrefix(ln, "https://") {
			seen[ln] = true
			out = append(out, ln)
		}
		if len(out) >= 25 {
			break
		}
	}
	return out
}

// loadTrackerCache reads the last downloaded tracker list (fast start, works offline).
func (m *Manager) loadTrackerCache() {
	if b, err := os.ReadFile(filepath.Join(m.cfgDir, "trackers.txt")); err == nil {
		m.mu.Lock()
		m.extraTrackers = parseTrackers(b)
		m.mu.Unlock()
	}
}

// refreshTrackers downloads a maintained list of fast public trackers, caches it,
// and announces to them for every unfinished torrent. Failures are harmless.
func (m *Manager) refreshTrackers() {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", trackerListURL, nil)
	req.Header.Set("User-Agent", "SwiftTorr/1.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		return
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return
	}
	list := parseTrackers(b)
	if len(list) < 3 {
		return
	}
	_ = os.WriteFile(filepath.Join(m.cfgDir, "trackers.txt"), b, 0o644)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.extraTrackers = list
	if m.set.AddTrackers {
		for _, it := range m.items {
			if !it.complete {
				it.t.AddTrackers([][]string{list})
			}
		}
	}
}
