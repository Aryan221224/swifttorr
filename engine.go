package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"github.com/anacrolix/torrent/types"
	"golang.org/x/time/rate"
)

// Settings are persisted in state.json.
type Settings struct {
	DownloadDir string `json:"downloadDir"`
	DownKBps    int    `json:"downKBps"` // 0 = unlimited
	UpKBps      int    `json:"upKBps"`   // 0 = unlimited
	MaxActive   int    `json:"maxActive"`
	ListenPort  int    `json:"listenPort"` // needs restart
	SeedAfter   bool   `json:"seedAfter"`
	AddTrackers bool   `json:"addTrackers"`
	SeqDefault  bool   `json:"seqDefault"`
	MaxConns    int    `json:"maxConns"` // per torrent
	// StreamCacheMB caps the disk used while playing (the rolling cache); 0 = default
	StreamCacheMB int `json:"streamCacheMB"`
	// NoSafeSearch turns Safe search off (search shows everything, adult results included).
	// Safe search is on by default, like TorrDroid.
	NoSafeSearch bool `json:"noSafeSearch"`
	// Adult: the master switch for adult content. Off (the default): no adult source is searched
	// (adult torrent sections and indexes, web video sites) and no adult result is shown, whatever
	// Safe search says. On: Safe search decides.
	Adult bool `json:"adult"`
	// WebQuality: the quality web videos play and download in: "auto" (default: adaptive, follows
	// the connection) or a height ("2160", "1080", "720", "480", "360"; that size or the nearest below)
	WebQuality string `json:"webQuality"`
	// Private: nothing about what is searched or watched is kept (see private.go).
	Private bool `json:"private"`
	// WifiOnly (phones): downloads and seeding wait while the phone is on mobile data.
	WifiOnly bool `json:"wifiOnly,omitempty"`
}

const defaultStreamCacheMB = 2048

func (s Settings) streamCache() int64 {
	mb := s.StreamCacheMB
	if mb <= 0 {
		mb = defaultStreamCacheMB
	}
	return int64(mb) << 20
}

// netBlocked holds back downloads and seeding (not what is being played) while the phone is on
// mobile data and "Download only on Wi-Fi" is on.
var netBlocked atomic.Bool

// existingDir is p or its nearest parent that exists.
func existingDir(p string) string {
	for {
		if _, err := os.Stat(p); err == nil || filepath.Dir(p) == p {
			return p
		}
		p = filepath.Dir(p)
	}
}

func defaultSettings() Settings {
	home, _ := os.UserHomeDir()
	s := Settings{
		DownloadDir:   filepath.Join(home, "Downloads", "SwiftTorr"),
		MaxActive:     4,
		ListenPort:    42069,
		SeedAfter:     true,
		AddTrackers:   true,
		MaxConns:      100,
		StreamCacheMB: defaultStreamCacheMB,
	}
	if mobileDefaults != nil {
		mobileDefaults(&s)
	}
	return s
}

type saved struct {
	Hash       string `json:"hash"`
	Name       string `json:"name"`
	Magnet     string `json:"magnet"`
	Paused     bool   `json:"paused"`
	Sequential bool   `json:"sequential"`
	Dir        string `json:"dir"`
	Added      int64  `json:"added"`
	Skip       []int  `json:"skip"` // unselected file indexes
	// StreamOnly torrents (started with Stream / Play in VLC from search) fetch only what the
	// player reads, and are deleted together with their data once playback has stopped.
	StreamOnly bool `json:"streamOnly,omitempty"`
}

type persisted struct {
	Settings Settings   `json:"settings"`
	Items    []saved    `json:"items"`
	Watches  []Watch    `json:"watches,omitempty"`
	Library  []LibEntry `json:"library,omitempty"`
}

type item struct {
	saved
	t         *torrent.Torrent
	lastRead  int64
	lastWrite int64
	downRate  float64
	upRate    float64
	skipDone  bool
	infoSaved bool
	notified  bool
	queued    bool
	winLo     int
	winHi     int
	err       string
	complete  bool
	streamTil time.Time
	tailDone  map[int]bool // files whose end has already been prefetched for streaming
	ring      *ringStore   // the rolling cache of a stream-only torrent
	// the player's latest window (see StreamHot): a new connection far from it is a seek
	hotLo, hotHi int
	hotSet       bool
	lastFlush    time.Time
}

// Manager owns the torrent client and all torrents.
type Manager struct {
	mu       sync.Mutex
	cl       *torrent.Client
	set      Settings
	items    map[string]*item
	cfgDir   string
	dl, ul   *rate.Limiter
	pc       storage.PieceCompletion
	stores   map[string]storage.ClientImplCloser
	events   []string // completion notifications, drained by the UI
	totalDn  float64
	totalUp  float64
	stopTick chan struct{}
	testing  bool

	extraTrackers []string // fresh public trackers (cached + refreshed online)

	watches  []*Watch
	library  []*LibEntry
	OnNotify func(title, body string)
	searchFn func(SearchOpts) ([]Result, map[string]string) // test hook; nil = Search
}

var publicTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://open.demonii.com:1337/announce",
	"udp://tracker.openbittorrent.com:6969/announce",
}

func kbToLimit(kb int) rate.Limit {
	if kb <= 0 {
		return rate.Inf
	}
	return rate.Limit(kb * 1024)
}

func burstFor(kb int) int {
	b := kb * 1024
	if b < 1<<20 {
		b = 1 << 20
	}
	return b
}

// NewManager creates the client, loads saved state and starts the tick loop.
func NewManager(cfgDir string, testing bool) (*Manager, error) {
	if !testing {
		peekCacheDir = filepath.Join(cfgDir, "thumbs")
	}
	if err := os.MkdirAll(filepath.Join(cfgDir, "torrents"), 0o755); err != nil {
		return nil, err
	}
	m := &Manager{
		cfgDir:   cfgDir,
		items:    map[string]*item{},
		stores:   map[string]storage.ClientImplCloser{},
		set:      defaultSettings(),
		stopTick: make(chan struct{}),
		testing:  testing,
	}
	var p persisted
	if b, err := os.ReadFile(filepath.Join(cfgDir, "state.json")); err == nil {
		if json.Unmarshal(b, &p) == nil {
			s := defaultSettings()
			if p.Settings.DownloadDir != "" {
				migrateAdult(b, &p.Settings)
				m.set = p.Settings
			} else {
				m.set = s
			}
			privateMode.Store(m.set.Private)
			if m.set.MaxActive <= 0 {
				m.set.MaxActive = 4
			}
			if m.set.ListenPort <= 0 {
				m.set.ListenPort = 42069
			}
			if m.set.MaxConns <= 0 {
				m.set.MaxConns = 100
			}
		}
	}
	if err := os.MkdirAll(m.set.DownloadDir, 0o755); err != nil {
		return nil, err
	}
	pc, err := storage.NewBoltPieceCompletion(cfgDir)
	if err != nil {
		return nil, fmt.Errorf("piece completion: %w", err)
	}
	m.pc = pc
	m.dl = rate.NewLimiter(kbToLimit(m.set.DownKBps), burstFor(m.set.DownKBps))
	m.ul = rate.NewLimiter(kbToLimit(m.set.UpKBps), burstFor(m.set.UpKBps))

	cfg := torrent.NewDefaultClientConfig()
	cfg.ListenPort = m.set.ListenPort
	cfg.DownloadRateLimiter = m.dl
	cfg.UploadRateLimiter = m.ul
	cfg.Seed = true
	applyTuning(cfg, m.set.MaxConns)
	if tuneClient != nil {
		tuneClient(cfg)
	}
	cfg.DefaultStorage = m.storeFor(m.set.DownloadDir)
	cfg.Logger.SetHandlers() // silence library logging
	if testing {
		cfg.NoDHT = true
		cfg.NoDefaultPortForwarding = true
		cfg.DisableIPv6 = true
		cfg.ListenPort = 0
	}
	if !testing {
		cfg.LocalServiceDiscovery = &torrent.LocalServiceDiscoveryConfig{} // find peers on the LAN instantly
	}
	cl, err := torrent.NewClient(cfg)
	if err != nil && cfg.LocalServiceDiscovery != nil {
		cfg.LocalServiceDiscovery = nil // multicast unavailable: retry without it
		cl, err = torrent.NewClient(cfg)
	}
	if err != nil && cfg.ListenPort != 0 {
		cfg.ListenPort = 0 // configured port busy: take a random free one rather than fail
		cl, err = torrent.NewClient(cfg)
	}
	if err != nil {
		return nil, err
	}
	m.cl = cl
	m.loadTrackerCache()
	if !testing {
		go m.refreshTrackers()
	}

	for _, s := range p.Items {
		m.restore(s)
	}
	for i := range p.Watches {
		w := p.Watches[i]
		w.running = false
		m.watches = append(m.watches, &w)
	}
	for i := range p.Library {
		e := p.Library[i]
		m.library = append(m.library, &e)
	}
	go m.tickLoop()
	go m.watchLoop()
	return m, nil
}

func (m *Manager) storeFor(dir string) storage.ClientImpl {
	if st, ok := m.stores[dir]; ok {
		return st
	}
	st := storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir:   dir,
		PieceCompletion: m.pc,
		DisableMmap:     mobileBuild, // shared storage on phones is a FUSE mount
	})
	m.stores[dir] = st
	return st
}

// streamCacheDir is where a stream-only torrent keeps what it has fetched.
func streamCacheDir(dir, hash string) string {
	return filepath.Join(streamCacheRoot(dir), hash)
}

// streamRoot, when set, holds every stream cache instead of the download folder (Android: the
// app's own storage, which is faster than shared storage and is removed with the app).
var streamRoot string

func streamCacheRoot(dir string) string {
	if streamRoot != "" {
		return streamRoot
	}
	return filepath.Join(dir, ".swifttorr-stream")
}

// streamStoreFor is the storage for stream-only torrents: a rolling cache of at most the
// configured size (see ringstore.go), deleted when the torrent goes away.
func (m *Manager) streamStoreFor(dir, hash string) *ringStore {
	budget := m.set.streamCache()
	if mobileBuild { // phones: never plan for more than what is free (less a safety margin)
		if free := freeDisk(existingDir(streamCacheRoot(dir))); free > 0 {
			budget = min(budget, free-(400<<20))
		}
	}
	return newRingStore(filepath.Join(streamCacheDir(dir, hash), "cache.bin"), budget)
}

// attachRing connects a stream-only torrent to its rolling cache: recycled pieces are reported
// back to the torrent (so they are fetched again if needed, e.g. after seeking back), and streams
// get more peer connections, since a high-bitrate file needs many peers at once.
func (m *Manager) attachRing(it *item) {
	if it.ring == nil {
		return
	}
	t := it.t
	it.ring.mu.Lock()
	it.ring.onEvict = func(i int) { t.Piece(i).UpdateCompletion() }
	it.ring.mu.Unlock()
	t.SetMaxEstablishedConns(streamConns(m.set.MaxConns))
}

func (m *Manager) torrentFile(hash string) string {
	return filepath.Join(m.cfgDir, "torrents", hash+".torrent")
}

func (m *Manager) restore(s saved) {
	var spec *torrent.TorrentSpec
	if mi, err := metainfo.LoadFromFile(m.torrentFile(s.Hash)); err == nil {
		spec, _ = torrent.TorrentSpecFromMetaInfoErr(mi)
	}
	if spec == nil && s.Magnet != "" {
		spec, _ = torrent.TorrentSpecFromMagnetUri(s.Magnet)
	}
	if spec == nil {
		return
	}
	if s.Dir == "" {
		s.Dir = m.set.DownloadDir
	}
	var ring *ringStore
	if s.StreamOnly {
		ring = m.streamStoreFor(s.Dir, s.Hash)
		spec.Storage = ring
	} else {
		spec.Storage = m.storeFor(s.Dir)
	}
	t, _, err := m.cl.AddTorrentSpec(spec)
	if err != nil {
		return
	}
	it := &item{saved: s, t: t, ring: ring}
	m.attachRing(it)
	m.watchWriteErrors(it)
	m.items[s.Hash] = it
}

func (m *Manager) saveLocked() {
	p := persisted{Settings: m.set}
	for _, it := range m.sorted() {
		p.Items = append(p.Items, it.saved)
	}
	for _, w := range m.watches {
		p.Watches = append(p.Watches, *w)
	}
	for _, e := range m.library {
		p.Library = append(p.Library, *e)
	}
	b, _ := json.MarshalIndent(p, "", " ")
	tmp := filepath.Join(m.cfgDir, "state.json.tmp")
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, filepath.Join(m.cfgDir, "state.json"))
	}
}

func (m *Manager) sorted() []*item {
	out := make([]*item, 0, len(m.items))
	for _, it := range m.items {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Added < out[j].Added })
	return out
}

// ---- adding ----

func (m *Manager) withTrackers(spec *torrent.TorrentSpec) {
	if !m.set.AddTrackers {
		return
	}
	spec.Trackers = append(spec.Trackers, publicTrackers)
	if len(m.extraTrackers) > 0 {
		spec.Trackers = append(spec.Trackers, m.extraTrackers)
	}
}

// addSpec adds a torrent; stream=true selects the sparse, temporary storage used for streaming.
func (m *Manager) addSpec(spec *torrent.TorrentSpec, magnet string, stream ...bool) (string, error) {
	streaming := len(stream) > 0 && stream[0]
	m.mu.Lock()
	defer m.mu.Unlock()
	hash := spec.InfoHash.HexString()
	if it, ok := m.items[hash]; ok {
		if !streaming && it.StreamOnly {
			// Download pressed on something that is only being streamed: playing and
			// downloading are separate, so turn it into a real download (full file, normal
			// storage, kept after playback). The temporary stream cache is dropped; a player
			// that is watching reconnects to the same URL and carries on from the download.
			if it.t.Info() != nil { // keep the metadata so nothing has to be fetched again
				mi := it.t.Metainfo()
				spec.InfoBytes = mi.InfoBytes
				var buf bytes.Buffer
				if mi.Write(&buf) == nil {
					_ = os.WriteFile(m.torrentFile(hash), buf.Bytes(), 0o644)
				}
			}
			if magnet == "" {
				magnet = it.Magnet
			}
			it.t.Drop()
			delete(m.items, hash)
			_ = os.RemoveAll(streamCacheDir(it.Dir, hash))
		} else {
			// merge trackers like other clients do for duplicates
			it.t.AddTrackers(spec.Trackers)
			return hash, errors.New("already added")
		}
	}
	dir := m.set.DownloadDir
	var ring *ringStore
	if streaming {
		ring = m.streamStoreFor(dir, hash)
		spec.Storage = ring
	} else {
		spec.Storage = m.storeFor(dir)
	}
	m.withTrackers(spec)
	t, _, err := m.cl.AddTorrentSpec(spec)
	if err != nil {
		return "", err
	}
	name := spec.DisplayName
	if name == "" {
		name = hash
	}
	it := &item{saved: saved{
		Hash: hash, Name: name, Magnet: magnet, Dir: dir,
		Sequential: m.set.SeqDefault, Added: time.Now().UnixNano(), StreamOnly: streaming,
	}, t: t, ring: ring}
	m.attachRing(it)
	m.watchWriteErrors(it)
	m.items[hash] = it
	m.saveLocked()
	return hash, nil
}

func (m *Manager) AddMagnet(uri string, stream ...bool) (string, error) {
	spec, err := torrent.TorrentSpecFromMagnetUri(strings.TrimSpace(uri))
	if err != nil {
		return "", fmt.Errorf("bad magnet link: %w", err)
	}
	return m.addSpec(spec, strings.TrimSpace(uri), stream...)
}

func (m *Manager) AddTorrentBytes(b []byte, stream ...bool) (string, error) {
	mi, err := metainfo.Load(bytes.NewReader(b))
	if err != nil {
		return "", fmt.Errorf("not a valid .torrent file: %w", err)
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return "", err
	}
	hash := spec.InfoHash.HexString()
	_ = os.WriteFile(m.torrentFile(hash), b, 0o644)
	return m.addSpec(spec, "", stream...)
}

func (m *Manager) AddURL(u string, stream ...bool) (string, error) {
	u = strings.TrimSpace(u)
	switch {
	case strings.HasPrefix(strings.ToLower(u), "magnet:"):
		return m.AddMagnet(u, stream...)
	case strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://"):
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
		req.Header.Set("User-Agent", "SwiftTorr/1.0")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return "", fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return "", err
		}
		return m.AddTorrentBytes(b, stream...)
	case strings.HasSuffix(strings.ToLower(u), ".torrent"):
		b, err := os.ReadFile(u)
		if err != nil {
			return "", err
		}
		return m.AddTorrentBytes(b, stream...)
	}
	return "", errors.New("expected a magnet link, .torrent URL or .torrent file path")
}

// watchWriteErrors surfaces disk write failures (disk full, path too long, no permission...). The
// library reacts by silently switching downloads off, which would otherwise look like a stuck
// torrent / a stream that ends immediately.
func (m *Manager) watchWriteErrors(it *item) {
	it.t.SetOnWriteChunkError(func(err error) {
		log.Printf("torrent %s: disk write failed: %v", it.Hash[:8], err)
		m.mu.Lock()
		it.err = "Can't write to disk: " + err.Error()
		m.mu.Unlock()
		it.t.DisallowDataDownload()
	})
}

// AddStream adds a torrent purely for streaming: nothing is queued for download except what the
// player reads, and the torrent and its data are removed when playback has been idle for a while.
// A torrent the user already has is left as it is.
func (m *Manager) AddStream(uri string) (string, error) {
	h, err := m.AddURL(uri, true)
	if err != nil {
		if err.Error() == "already added" {
			return h, nil // already in the list: play it as it is
		}
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if it, ok := m.items[h]; ok {
		it.Sequential = false
		m.saveLocked()
	}
	return h, nil
}

var streamIdleGrace = 4 * time.Minute

// ---- control ----

func (m *Manager) get(hash string) (*item, error) {
	it, ok := m.items[strings.ToLower(hash)]
	if !ok {
		return nil, errors.New("no such torrent")
	}
	return it, nil
}

func (m *Manager) SetPaused(hash string, paused bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, err := m.get(hash)
	if err != nil {
		return err
	}
	it.Paused = paused
	m.saveLocked()
	return nil
}

func (m *Manager) SetSequential(hash string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, err := m.get(hash)
	if err != nil {
		return err
	}
	it.Sequential = on
	if !on {
		m.clearWindow(it)
	}
	m.saveLocked()
	return nil
}

func (m *Manager) Recheck(hash string) error {
	m.mu.Lock()
	it, err := m.get(hash)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	go it.t.VerifyData()
	return nil
}

func (m *Manager) Remove(hash string, deleteFiles bool) error {
	m.mu.Lock()
	it, err := m.get(hash)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	var paths []string
	root := ""
	isDir := false
	if info := it.t.Info(); info != nil && deleteFiles {
		name := info.BestName()
		isDir = info.IsDir()
		if safeName(name) {
			root = filepath.Join(it.Dir, name)
		}
		_ = paths
	}
	streamDir := ""
	if it.StreamOnly {
		streamDir = streamCacheDir(it.Dir, it.Hash)
		root = ""
	}
	it.t.Drop()
	delete(m.items, it.Hash)
	_ = os.Remove(m.torrentFile(it.Hash))
	m.saveLocked()
	m.mu.Unlock()
	if streamDir != "" {
		_ = os.RemoveAll(streamDir) // stream-only data is temporary: always cleaned up
	}
	if deleteFiles && root != "" {
		if isDir {
			_ = os.RemoveAll(root)
		} else {
			_ = os.Remove(root)
			_ = os.Remove(root + ".part")
		}
	}
	return nil
}

func safeName(n string) bool {
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, `/\`) || strings.Contains(n, "..") {
		return false
	}
	return true
}

// SetSkip stores which files are unselected and applies it.
func (m *Manager) SetSkip(hash string, skip []int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, err := m.get(hash)
	if err != nil {
		return err
	}
	it.Skip = skip
	it.skipDone = false
	m.saveLocked()
	return nil
}

// SetSafeSearch turns Safe search on or off.
func (m *Manager) SetSafeSearch(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.set.NoSafeSearch = !on
	m.saveLocked()
}

func (m *Manager) SetPrivate(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.set.Private = on
	privateMode.Store(on)
	m.saveLocked()
}

// SetAdult turns adult content on or off (the master switch over Safe search).
func (m *Manager) SetAdult(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.set.Adult = on
	m.saveLocked()
}

func (m *Manager) webQuality() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.set.WebQuality == "" {
		return "auto"
	}
	return m.set.WebQuality
}

func (m *Manager) adultOn() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.set.Adult
}

// safeSearchOff: adult sources are searched and adult results shown only with Adult content on
// and Safe search off.
func (m *Manager) safeSearchOff() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.set.Adult && m.set.NoSafeSearch
}

// migrateAdult: state saved before the Adult content switch existed keeps what it showed then
// (Safe search off meant adult results were shown).
func migrateAdult(state []byte, s *Settings) {
	var raw struct {
		Settings map[string]json.RawMessage `json:"settings"`
	}
	if json.Unmarshal(state, &raw) != nil {
		return
	}
	if _, ok := raw.Settings["adult"]; !ok {
		s.Adult = s.NoSafeSearch
	}
}

func (m *Manager) UpdateSettings(s Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.DownloadDir == "" {
		s.DownloadDir = m.set.DownloadDir
	}
	if err := os.MkdirAll(s.DownloadDir, 0o755); err != nil {
		return err
	}
	if s.DownloadDir != m.set.DownloadDir {
		if err := checkDownloadDir(s.DownloadDir); err != nil {
			return err
		}
	}
	if s.MaxActive < 1 {
		s.MaxActive = 1
	}
	if s.MaxConns < 10 {
		s.MaxConns = 10
	}
	if s.ListenPort <= 0 || s.ListenPort > 65535 {
		s.ListenPort = m.set.ListenPort
	}
	if s.StreamCacheMB <= 0 {
		s.StreamCacheMB = m.set.StreamCacheMB
	}
	s.StreamCacheMB = min(max(s.StreamCacheMB, int(minStreamCache>>20)), 65536)
	switch s.WebQuality {
	case "auto", "2160", "1080", "720", "480", "360":
	default:
		s.WebQuality = "auto"
	}
	m.set = s
	privateMode.Store(s.Private)
	m.dl.SetLimit(kbToLimit(s.DownKBps))
	m.dl.SetBurst(burstFor(s.DownKBps))
	m.ul.SetLimit(kbToLimit(s.UpKBps))
	m.ul.SetBurst(burstFor(s.UpKBps))
	for _, it := range m.items {
		if it.ring != nil {
			it.t.SetMaxEstablishedConns(streamConns(s.MaxConns))
		} else if it.t.Info() != nil {
			it.t.SetMaxEstablishedConns(s.MaxConns)
		}
	}
	m.saveLocked()
	return nil
}

func (m *Manager) Settings() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.set
}

// ---- views ----

type TView struct {
	Hash       string  `json:"hash"`
	Name       string  `json:"name"`
	State      string  `json:"state"`
	Size       int64   `json:"size"`
	Done       int64   `json:"done"`
	Progress   float64 `json:"progress"`
	Down       float64 `json:"down"`
	Up         float64 `json:"up"`
	Peers      int     `json:"peers"`
	Seeds      int     `json:"seeds"`
	ETA        int64   `json:"eta"`
	Paused     bool    `json:"paused"`
	Sequential bool    `json:"sequential"`
	StreamOnly bool    `json:"streamOnly,omitempty"`
	HasInfo    bool    `json:"hasInfo"`
	Added      int64   `json:"added"`
	Uploaded   int64   `json:"uploaded"`
	Ratio      float64 `json:"ratio"`
	Magnet     string  `json:"magnet"`
	Err        string  `json:"err,omitempty"`
}

type FView struct {
	Index    int    `json:"index"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Done     int64  `json:"done"`
	Selected bool   `json:"selected"`
	Media    bool   `json:"media"`
}

type State struct {
	Torrents []TView  `json:"torrents"`
	Settings Settings `json:"settings"`
	Down     float64  `json:"down"`
	Up       float64  `json:"up"`
	Port     int      `json:"port"`
	Free     int64    `json:"free"`
}

// Pulse reports whether anything is downloading, the global rates, and torrents
// that finished since the last call (used for sleep-blocking, tray text and toasts).
func (m *Manager) Pulse() (downloading bool, down, up float64, finished []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, it := range m.items {
		if !it.Paused && !it.complete && !it.queued {
			downloading = true
		}
	}
	finished, m.events = m.events, nil
	return downloading, m.totalDn, m.totalUp, finished
}

func (m *Manager) magnetOf(it *item) string {
	mi := it.t.Metainfo()
	if it.t.Info() != nil {
		if mg, err := mi.MagnetV2(); err == nil {
			return mg.String()
		}
	}
	if it.Magnet != "" {
		return it.Magnet
	}
	return "magnet:?xt=urn:btih:" + it.Hash
}

func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := State{Settings: m.set, Down: m.totalDn, Up: m.totalUp, Port: m.cl.LocalPort(),
		Free: freeDisk(m.set.DownloadDir)}
	for _, it := range m.sorted() {
		st.Torrents = append(st.Torrents, m.view(it))
	}
	if st.Torrents == nil {
		st.Torrents = []TView{}
	}
	return st
}

func (m *Manager) view(it *item) TView {
	v := TView{Hash: it.Hash, Name: it.Name, Paused: it.Paused, Sequential: it.Sequential, StreamOnly: it.StreamOnly,
		Added: it.Added, Down: it.downRate, Up: it.upRate, Err: it.err}
	stats := it.t.Stats()
	v.Peers = stats.ActivePeers
	v.Seeds = stats.ConnectedSeeders
	v.Uploaded = stats.BytesWrittenData.Int64()
	info := it.t.Info()
	if info != nil {
		v.HasInfo = true
		v.Name = it.t.Name()
		v.Size = it.t.Length()
		v.Done = it.t.BytesCompleted()
		if v.Size > 0 {
			v.Progress = float64(v.Done) / float64(v.Size)
		}
		var wanted, wantedDone int64
		for i, f := range it.t.Files() {
			if !contains(it.Skip, i) {
				wanted += f.Length()
				wantedDone += f.BytesCompleted()
			}
		}
		if wanted > 0 {
			v.Size, v.Done = wanted, wantedDone
			v.Progress = float64(wantedDone) / float64(wanted)
		}
		if v.Done > 0 {
			v.Ratio = float64(v.Uploaded) / float64(v.Done)
		}
		if it.downRate > 1 && v.Size > v.Done {
			v.ETA = int64(float64(v.Size-v.Done) / it.downRate)
		}
	}
	v.Magnet = m.magnetOf(it)
	switch {
	case it.Paused:
		v.State = "paused"
	case !v.HasInfo && netBlocked.Load() && !it.StreamOnly:
		v.State = "wifi"
	case !v.HasInfo:
		v.State = "metadata"
	case it.complete:
		if m.set.SeedAfter {
			v.State = "seeding"
		} else {
			v.State = "finished"
		}
	case netBlocked.Load() && !it.StreamOnly:
		v.State = "wifi" // waiting for Wi-Fi
	case it.queued:
		v.State = "queued"
	default:
		v.State = "downloading"
	}
	return v
}

func contains(a []int, x int) bool {
	for _, v := range a {
		if v == x {
			return true
		}
	}
	return false
}

var mediaExt = map[string]bool{".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".webm": true, ".m4v": true,
	".mp3": true, ".flac": true, ".m4a": true, ".ogg": true, ".wav": true, ".opus": true, ".ts": true, ".wmv": true}

func (m *Manager) Files(hash string) ([]FView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, err := m.get(hash)
	if err != nil {
		return nil, err
	}
	if it.t.Info() == nil {
		return []FView{}, nil
	}
	var out []FView
	for i, f := range it.t.Files() {
		p := f.DisplayPath()
		out = append(out, FView{Index: i, Path: p, Size: f.Length(), Done: f.BytesCompleted(),
			Selected: !contains(it.Skip, i), Media: mediaExt[strings.ToLower(filepath.Ext(p))]})
	}
	return out, nil
}

// FilePath returns the on-disk path of file idx (for "open"), validated.
func (m *Manager) FilePath(hash string, idx int) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, err := m.get(hash)
	if err != nil {
		return "", err
	}
	info := it.t.Info()
	if info == nil {
		return "", errors.New("metadata not ready")
	}
	name := info.BestName()
	if !safeName(name) {
		return "", errors.New("unsafe name")
	}
	if idx < 0 {
		return filepath.Join(it.Dir, name), nil
	}
	files := it.t.Files()
	if idx >= len(files) {
		return "", errors.New("bad file index")
	}
	if !info.IsDir() {
		return filepath.Join(it.Dir, name), nil
	}
	rel := filepath.FromSlash(files[idx].DisplayPath())
	full := filepath.Join(it.Dir, name, rel)
	if !strings.HasPrefix(full, filepath.Join(it.Dir, name)) {
		return "", errors.New("unsafe path")
	}
	return full, nil
}

var videoExt = map[string]bool{".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".webm": true, ".m4v": true, ".ts": true, ".wmv": true}

// PickMedia waits (up to wait) for the torrent's metadata and returns the index of the file to
// play: the largest video file, else the largest media file. It also turns on sequential
// download so the start of the file arrives first.
func (m *Manager) PickMedia(hash string, wait time.Duration) (int, error) {
	deadline := time.Now().Add(wait)
	for {
		m.mu.Lock()
		it, err := m.get(hash)
		if err != nil {
			m.mu.Unlock()
			return -1, err
		}
		if it.t.Info() != nil {
			best, bestVid := -1, -1
			var bl, bvl int64
			for i, f := range it.t.Files() {
				ext := strings.ToLower(filepath.Ext(f.DisplayPath()))
				if videoExt[ext] && f.Length() > bvl {
					bestVid, bvl = i, f.Length()
				}
				if mediaExt[ext] && f.Length() > bl {
					best, bl = i, f.Length()
				}
			}
			if bestVid >= 0 {
				best = bestVid
			}
			if best < 0 {
				m.mu.Unlock()
				return -1, errors.New("no video file in this torrent")
			}
			if !it.Sequential && !it.StreamOnly {
				it.Sequential = true
				m.saveLocked()
			}
			m.mu.Unlock()
			return best, nil
		}
		m.mu.Unlock()
		if time.Now().After(deadline) {
			return -1, errors.New("couldn't get the file list from peers yet (no seeds reachable?) — try again in a moment")
		}
		time.Sleep(400 * time.Millisecond)
	}
}

// StreamFile returns a reader for HTTP streaming of a file while it downloads.
func (m *Manager) StreamFile(hash string, idx int) (torrent.Reader, *torrent.File, error) {
	r, f, _, err := m.streamFile(hash, idx, 0)
	return r, f, err
}

// streamFile is StreamFile for a player (peek 0) or a timeline-peek connection (peek 1 or 2, see
// peek.go); it also returns the torrent.
func (m *Manager) streamFile(hash string, idx, peek int) (torrent.Reader, *torrent.File, *torrent.Torrent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, err := m.get(hash)
	if err != nil {
		return nil, nil, nil, err
	}
	if it.t.Info() == nil {
		return nil, nil, nil, errors.New("metadata not ready")
	}
	files := it.t.Files()
	if idx < 0 || idx >= len(files) {
		return nil, nil, nil, errors.New("bad file index")
	}
	f := files[idx]
	// Watching never turns into downloading: the reader fetches just what is played (its own
	// piece priorities), and a file the user left unselected stays unselected.
	if it.StreamOnly {
		// Stream-only files are sparse, so only the played part needs room; keep a margin of
		// the read-ahead window plus 256 MB so playback can't fill the drive.
		need := streamReadahead(f.Length()) + 256<<20
		if it.ring != nil {
			need = it.ring.budget + 256<<20 // the rolling cache never grows past its size
		}
		if free := freeDisk(existingDir(streamCacheRoot(it.Dir))); free > 0 && free < need {
			return nil, nil, nil, fmt.Errorf("not enough free disk space to stream this (%d MB free, need about %d MB)", free>>20, need>>20)
		}
	}
	it.Paused = false
	it.queued = false
	it.streamTil = time.Now().Add(30 * time.Second)
	it.t.AllowDataDownload()
	r := f.NewReader()
	var cache int64
	if it.ring != nil {
		cache = it.ring.budget
	}
	if peek > 0 {
		tuneForPeek(r, peek)
	} else {
		tuneReader(r, f, cache)
	}
	m.prefetchTail(it, f)
	return r, f, it.t, nil
}

// ---- tick loop: rates, queue, sequential, file selection ----

func (m *Manager) clearWindow(it *item) {
	if it.t.Info() == nil || it.winHi <= it.winLo {
		return
	}
	n := it.t.NumPieces()
	for i := it.winLo; i < it.winHi && i < n; i++ {
		it.t.Piece(i).SetPriority(types.PiecePriorityNone)
	}
	it.winLo, it.winHi = 0, 0
}

func (m *Manager) tickLoop() {
	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	saveEvery := 0
	for {
		select {
		case <-m.stopTick:
			return
		case <-tk.C:
			m.mu.Lock()
			m.tick()
			saveEvery++
			if saveEvery%20 == 0 {
				m.saveLocked()
			}
			m.mu.Unlock()
		}
	}
}

func (m *Manager) tick() {
	var totD, totU float64
	active := 0
	var expired []string
	for _, it := range m.sorted() {
		if it.StreamOnly {
			last := time.Unix(0, it.Added)
			if it.streamTil.After(last) {
				last = it.streamTil
			}
			grace := streamIdleGrace
			if m.set.Private {
				grace = 15 * time.Second // private: the stream and its cache go as soon as the player closes
			}
			if time.Since(last) > grace {
				expired = append(expired, it.Hash)
			}
		}
		stats := it.t.Stats()
		rd := stats.BytesReadUsefulData.Int64()
		wr := stats.BytesWrittenData.Int64()
		dr := float64(rd - it.lastRead)
		ur := float64(wr - it.lastWrite)
		if it.lastRead == 0 && it.lastWrite == 0 {
			dr, ur = 0, 0
		}
		it.lastRead, it.lastWrite = rd, wr
		it.downRate = it.downRate*0.6 + dr*0.4
		it.upRate = it.upRate*0.6 + ur*0.4
		if it.downRate < 1 {
			it.downRate = 0
		}
		if it.upRate < 1 {
			it.upRate = 0
		}
		totD += it.downRate
		totU += it.upRate

		info := it.t.Info()
		if info == nil {
			if it.Paused || (netBlocked.Load() && !it.StreamOnly) {
				it.t.DisallowDataDownload()
			} else if !it.queued {
				it.t.AllowDataDownload()
			}
			continue
		}
		if it.Name == "" || it.Name == it.Hash {
			it.Name = it.t.Name()
		} else if it.Name != it.t.Name() {
			it.Name = it.t.Name()
		}
		if !it.infoSaved {
			mi := it.t.Metainfo()
			var buf bytes.Buffer
			if mi.Write(&buf) == nil {
				_ = os.WriteFile(m.torrentFile(it.Hash), buf.Bytes(), 0o644)
			}
			it.infoSaved = true
			it.t.SetMaxEstablishedConns(m.set.MaxConns)
			m.saveLocked()
		}
		if !it.skipDone {
			for i, f := range it.t.Files() {
				if contains(it.Skip, i) || it.StreamOnly {
					f.SetPriority(types.PiecePriorityNone)
				} else {
					f.SetPriority(types.PiecePriorityNormal)
				}
			}
			it.skipDone = true
		}
		// completion = every selected file complete
		complete := true
		for i, f := range it.t.Files() {
			if !contains(it.Skip, i) && f.BytesCompleted() < f.Length() {
				complete = false
				break
			}
		}
		if complete && !it.complete && !it.notified {
			it.notified = true
			m.events = append(m.events, it.Name)
		}
		if !complete {
			it.notified = false
		}
		it.complete = complete

		// queue
		it.queued = false
		switch {
		case it.Paused:
			it.t.DisallowDataDownload()
			it.t.DisallowDataUpload()
		case complete:
			it.t.DisallowDataDownload()
			if m.set.SeedAfter && !netBlocked.Load() {
				it.t.AllowDataUpload()
			} else {
				it.t.DisallowDataUpload()
			}
		case time.Now().Before(it.streamTil):
			// a player is streaming this torrent: never queue it
			active++
			it.t.AllowDataDownload()
			it.t.AllowDataUpload()
		case it.StreamOnly:
			// stream-only and nobody is watching: fetch nothing more (it's removed after the
			// idle grace, or resumes the moment a player opens it again)
			it.t.DisallowDataDownload()
			it.t.DisallowDataUpload()
		case netBlocked.Load():
			it.t.DisallowDataDownload()
			it.t.DisallowDataUpload()
		default:
			if active < m.set.MaxActive && !streamFirst() {
				active++
				it.t.AllowDataDownload()
				it.t.AllowDataUpload()
			} else {
				it.queued = true
				it.t.DisallowDataDownload()
			}
		}

		// sequential window
		if it.Sequential && !complete && !it.Paused && !it.queued {
			m.sequentialWindow(it)
		} else if it.winHi > it.winLo {
			m.clearWindow(it)
		}
	}
	m.totalDn, m.totalUp = totD, totU
	for _, h := range expired { // tick holds m.mu; Remove takes it, so run it after we return
		go func(h string) { _ = m.Remove(h, true) }(h)
	}
}

// sequentialWindow gives high priority to the next N missing pieces of the
// selected files, in file order, so playback can start early.
func (m *Manager) sequentialWindow(it *item) {
	const window = 24
	t := it.t
	var want []int
	for i, f := range t.Files() {
		if contains(it.Skip, i) {
			continue
		}
		for p := f.BeginPieceIndex(); p < f.EndPieceIndex() && len(want) < window; p++ {
			if !t.PieceState(p).Complete {
				want = append(want, p)
			}
		}
		if len(want) >= window {
			break
		}
	}
	m.clearWindow(it)
	if len(want) == 0 {
		return
	}
	for _, p := range want {
		t.Piece(p).SetPriority(types.PiecePriorityHigh)
	}
	it.winLo, it.winHi = want[0], want[len(want)-1]+1
	// pieces in between that are complete just get reset on the next pass; fine.
}

func (m *Manager) Close() {
	close(m.stopTick)
	m.mu.Lock()
	m.saveLocked()
	m.mu.Unlock()
	m.cl.Close()
	m.pc.Close()
}

// PauseAll pauses or resumes every torrent (tray menu).
func (m *Manager) PauseAll(p bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, it := range m.items {
		it.Paused = p
	}
	m.saveLocked()
}

// DownloadDir returns the current default download folder.
func (m *Manager) DownloadDir() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.set.DownloadDir
}

// TouchStream keeps a streamed torrent active while a player stays connected.
func (m *Manager) TouchStream(hash string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if it, err := m.get(hash); err == nil {
		it.streamTil = time.Now().Add(30 * time.Second)
	}
}
