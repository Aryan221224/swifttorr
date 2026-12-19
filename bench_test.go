package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"
)

// In-memory read-only storage: every piece complete, data served from one shared buffer.
type memStore struct{ data []byte }
type memPiece struct {
	d []byte
	p metainfo.Piece
}

func (m memStore) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{Piece: func(p metainfo.Piece) storage.PieceImpl { return memPiece{m.data, p} },
		PieceWithHash: func(p metainfo.Piece, _ g.Option[[]byte]) storage.PieceImpl { return memPiece{m.data, p} }}, nil
}
func (p memPiece) ReadAt(b []byte, off int64) (int, error) {
	start := p.p.Offset() + off
	if start >= int64(len(p.d)) {
		return 0, io.EOF
	}
	n := copy(b, p.d[start:min(int64(len(p.d)), p.p.Offset()+p.p.Length())])
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}
func (p memPiece) WriteAt(b []byte, off int64) (int, error) { return len(b), nil }
func (p memPiece) MarkComplete() error                      { return nil }
func (p memPiece) MarkNotComplete() error                   { return nil }
func (p memPiece) Completion() storage.Completion {
	return storage.Completion{Ok: true, Complete: true}
}

type scenario struct {
	name       string
	seeders    int
	seedKBps   int // per-seeder upload cap, 0 = unlimited
	sizeMB     int
	pieceKB    int
	tune       func(cfg *torrent.ClientConfig, dir string)
	completion func(dir string) storage.PieceCompletion
}

func baselineCfg(cfg *torrent.ClientConfig, dir string) {
	// what the first release shipped: library defaults + 60 conns, unlimited rates
	cfg.EstablishedConnsPerTorrent = 60
}

func runScenario(t *testing.T, sc scenario, data []byte, mi *metainfo.MetaInfo) (secs float64, mbps float64) {
	var seeders []*torrent.Client
	var addrs []torrent.PeerInfo
	for i := 0; i < sc.seeders; i++ {
		cfg := torrent.NewDefaultClientConfig()
		cfg.NoDHT, cfg.NoDefaultPortForwarding, cfg.DisableIPv6, cfg.Seed = true, true, true, true
		cfg.ListenPort = 0
		cfg.DefaultStorage = memStore{data}
		if sc.seedKBps > 0 {
			cfg.UploadRateLimiter = rate.NewLimiter(rate.Limit(sc.seedKBps*1024), 32<<10)
		}
		cl, err := torrent.NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		seeders = append(seeders, cl)
		if _, err := cl.AddTorrent(mi); err != nil {
			t.Fatal(err)
		}
		addrs = append(addrs, torrent.PeerInfo{Addr: mustAddr(net.JoinHostPort("127.0.0.1", itoa(cl.LocalPort()))), Trusted: true})
	}
	defer func() {
		for _, s := range seeders {
			s.Close()
		}
	}()
	dir := t.TempDir()
	cfg := torrent.NewDefaultClientConfig()
	cfg.NoDHT, cfg.NoDefaultPortForwarding, cfg.DisableIPv6 = true, true, true
	cfg.ListenPort = 0
	cfg.Seed = true
	pc, err := storage.NewBoltPieceCompletion(dir)
	if sc.completion != nil {
		pc = sc.completion(dir)
		err = nil
	}
	if err != nil {
		t.Fatal(err)
	}
	st := storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: dir, PieceCompletion: pc})
	cfg.DefaultStorage = st
	sc.tune(cfg, dir)
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cl.Close(); st.Close(); pc.Close() }()
	runtime.GC()
	start := time.Now()
	tt, _ := cl.AddTorrent(mi)
	tt.AddPeers(addrs)
	<-tt.GotInfo()
	tt.DownloadAll()
	if os.Getenv("BENCHDBG") != "" {
		go func() {
			time.Sleep(4 * time.Second)
			st := tt.Stats()
			fmt.Printf("DBG active=%d total=%d pending=%d half=%d  bytes=%d seeders-conn=%d\n", st.ActivePeers, st.TotalPeers, st.PendingPeers, st.HalfOpenPeers, tt.BytesCompleted(), tt.Stats().ConnectedSeeders)
		}()
	}
	select {
	case <-tt.Complete().On():
	case <-time.After(240 * time.Second):
		t.Fatalf("%s timed out at %d%%", sc.name, tt.BytesCompleted()*100/tt.Length())
	}
	secs = time.Since(start).Seconds()
	// verify content
	got, _ := os.ReadFile(filepath.Join(dir, "bench.bin"))
	if !bytes.Equal(got, data) {
		t.Fatalf("%s: corrupt download", sc.name)
	}
	return secs, float64(len(data)) / 1e6 / secs
}

func makeTorrent(t *testing.T, sizeMB, pieceKB int) ([]byte, *metainfo.MetaInfo) {
	data := make([]byte, sizeMB<<20)
	_, _ = rand.Read(data)
	info := metainfo.Info{PieceLength: int64(pieceKB) << 10, Name: "bench.bin", Length: int64(len(data))}
	var err error
	info.Pieces, err = metainfo.GeneratePieces(bytes.NewReader(data), info.PieceLength, nil)
	if err != nil {
		t.Fatal(err)
	}
	ib, _ := bencodeMarshal(info)
	return data, &metainfo.MetaInfo{InfoBytes: ib}
}

func TestBench(t *testing.T) {
	if os.Getenv("BENCH") == "" {
		t.Skip("set BENCH=1")
	}
	type variant struct {
		name string
		tune func(*torrent.ClientConfig, string)
	}
	tuned := func(cfg *torrent.ClientConfig, dir string) { applyTuning(cfg, 100) }
	runSet := func(title string, sc scenario, variants []variant) {
		data, mi := makeTorrent(t, sc.sizeMB, sc.pieceKB)
		fmt.Printf("\n== %s: %d seeders, %d MB, %d KiB pieces, per-seeder cap %d KB/s ==\n", title, sc.seeders, sc.sizeMB, sc.pieceKB, sc.seedKBps)
		for _, v := range variants {
			s := sc
			s.name, s.tune = v.name, v.tune
			var best float64
			var bestT float64
			for r := 0; r < 2; r++ {
				secs, mb := runScenario(t, s, data, mi)
				if mb > best {
					best, bestT = mb, secs
				}
			}
			fmt.Printf("  %-34s %6.1f MB/s  (%.1fs, best of 2)\n", v.name, best, bestT)
		}
	}
	if os.Getenv("ABLATE") != "" {
		with := func(f func(*torrent.ClientConfig)) func(*torrent.ClientConfig, string) {
			return func(c *torrent.ClientConfig, _ string) { f(c) }
		}
		runSet("ablation: 160 slow peers", scenario{seeders: 160, seedKBps: 250, sizeMB: 384, pieceKB: 256}, []variant{
			{"baseline 60 conns", baselineCfg},
			{"60 conns + faster dialing only", with(func(c *torrent.ClientConfig) { applyTuning(c, 60) })},
			{"100 conns, default dialing", with(func(c *torrent.ClientConfig) { c.EstablishedConnsPerTorrent = 100 })},
			{"100 conns + tuned (shipping)", with(func(c *torrent.ClientConfig) { applyTuning(c, 100) })},
			{"150 conns + tuned", with(func(c *torrent.ClientConfig) { applyTuning(c, 150) })},
			{"250 conns + tuned", with(func(c *torrent.ClientConfig) { applyTuning(c, 250) })},
		})
		return
	}
	runSet("ceiling (client-bound)", scenario{seeders: 6, sizeMB: 768, pieceKB: 1024}, []variant{
		{"baseline (v1 defaults)", baselineCfg}, {"tuned", tuned}})
	runSet("many slow peers (ramp/conn cap)", scenario{seeders: 160, seedKBps: 250, sizeMB: 384, pieceKB: 256}, []variant{
		{"baseline (v1 defaults)", baselineCfg}, {"tuned", tuned}})
}
