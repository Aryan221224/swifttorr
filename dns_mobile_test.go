//go:build mobile

package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDNSCache(t *testing.T) {
	old := dnsAsk
	defer func() { dnsAsk = old }()
	var asks atomic.Int32
	var fail atomic.Bool
	dnsAsk = func(ctx context.Context, h string) ([]net.IPAddr, error) {
		asks.Add(1)
		time.Sleep(50 * time.Millisecond)
		if fail.Load() {
			return nil, errors.New("no such host")
		}
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.2")}, {IP: net.ParseIP("127.0.0.1")}}, nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	c := &http.Client{Transport: &http.Transport{DialContext: cachedDial, DisableKeepAlives: true}}
	get := func() error {
		r, err := c.Get("http://some.test:" + u.Port() + "/")
		if err == nil {
			r.Body.Close()
		}
		return err
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := get(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := asks.Load(); n != 1 {
		t.Fatalf("20 requests made %d lookups", n)
	}
	fail.Store(true) // the resolver is down and the answer is old: it still serves
	dnsMu.Lock()
	dnsMap["some.test"].at = time.Now().Add(-time.Hour)
	dnsMu.Unlock()
	if err := get(); err != nil {
		t.Fatal(err)
	}
	if err := func() error { _, err := c.Get("http://other.test/"); return err }(); err == nil {
		t.Fatal("a name that doesn't resolve must fail")
	}
}

// The first question is lost: the answer to the second one must come through at once.
func TestDNSAskAgain(t *testing.T) {
	old := dnsAsk
	defer func() { dnsAsk = old }()
	var n atomic.Int32
	dnsAsk = func(ctx context.Context, h string) ([]net.IPAddr, error) {
		if n.Add(1) == 1 {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if h != "Lost.test" {
			t.Errorf("asked for %q", h)
		}
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}
	t0 := time.Now()
	ips, err := lookupIPs(t.Context(), "lost.test")
	if err != nil || len(ips) != 1 || time.Since(t0) > 1700*time.Millisecond {
		t.Fatal(ips, err, time.Since(t0))
	}
	n.Store(0)
	dnsAsk = func(ctx context.Context, h string) ([]net.IPAddr, error) {
		n.Add(1)
		return nil, errors.New("no such host")
	}
	if _, err := lookupIPs(t.Context(), "none.test"); err == nil || n.Load() != 1 {
		t.Fatal("a clear no must be final", err, n.Load())
	}
}

func TestYtProxy(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer srv.Close()
	get := func(proxy string) error {
		pu, _ := url.Parse(proxy)
		tr := srv.Client().Transport.(*http.Transport).Clone()
		tr.Proxy = http.ProxyURL(pu)
		r, err := (&http.Client{Transport: tr}).Get(srv.URL)
		if err == nil {
			r.Body.Close()
		}
		return err
	}
	p := ytProxy()
	if err := get(p); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(p)
	if get("http://swifttorr:wrong@"+u.Host) == nil || get("http://"+u.Host) == nil {
		t.Fatal("the proxy lets others in")
	}
}

func TestImages(t *testing.T) {
	old := dnsAsk
	defer func() { dnsAsk = old }()
	dnsAsk = func(ctx context.Context, h string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			http.Error(w, "busy", 503)
			return
		}
		if r.Header.Get("Referer") != "https://site.test/v/1" {
			http.Error(w, "no", 403)
			return
		}
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n0000"))
	}))
	defer srv.Close()
	setupMobileHTTP()
	u, _ := url.Parse(srv.URL)
	pic := "http://pics.test:" + u.Port() + "/a.png"
	for i := 0; i < 2; i++ {
		if x, err := fetchImage(t.Context(), pic, "https://site.test/v/1"); err != nil || x.typ != "image/png" {
			t.Fatal(x.typ, err)
		}
	}
	if n.Load() != 2 {
		t.Fatalf("%d requests: the second time must come from memory", n.Load())
	}
	for _, bad := range []string{"http://127.0.0.1:1/", "http://localhost/x", "file:///etc/passwd", "https://10.0.0.1/a.png"} {
		if _, err := fetchImage(t.Context(), bad, ""); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

// A name server that stops answering is noticed; then the app asks it (nearly) nothing until it's
// back, thumbnails don't queue up behind it, and all goes on by itself.
func TestNameServerDown(t *testing.T) {
	old, gap, wait := dnsAsk, dnsProbeGap, dnsWait
	defer func() { dnsAsk, dnsProbeGap, dnsWait = old, gap, wait; netChanged() }()
	netChanged()
	dnsProbeGap, dnsWait = 200*time.Millisecond, 900*time.Millisecond
	var up atomic.Bool
	var asks atomic.Int32
	dnsAsk = func(ctx context.Context, h string) ([]net.IPAddr, error) {
		asks.Add(1)
		if up.Load() {
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		}
		time.Sleep(time.Second)
		return nil, errors.New("no such host")
	}
	for _, h := range []string{"a-down.test", "b-down.test", "c-down.test"} {
		_, _ = lookupIPs(context.Background(), h)
	}
	time.Sleep(1200 * time.Millisecond)
	if !dnsDown() {
		t.Fatal("three unanswered lookups, an unanswered check, and still not down")
	}
	n := asks.Load()
	t0 := time.Now()
	for i := 0; i < 300; i++ {
		if _, err := fetchImage(context.Background(), "https://pics"+strconv.Itoa(i)+"-down.test/1.jpg", ""); !errors.Is(err, errNoLookup) {
			t.Fatal(err)
		}
		if _, err := trackerAddr("udp4", "tracker"+strconv.Itoa(i)+"-down.test:80"); !errors.Is(err, errNoLookup) {
			t.Fatal(err)
		}
	}
	if d := time.Since(t0); d > 300*time.Millisecond || asks.Load() > n+2 {
		t.Fatalf("600 requests took %v and %d lookups while the name server was down", d, asks.Load()-n)
	}
	up.Store(true)
	time.Sleep(1500 * time.Millisecond)
	if dnsDown() {
		t.Fatal("not noticed that the name server is back")
	}
	if _, err := lookupIPs(context.Background(), "a-down.test"); err != nil && !dnsRetrySoon("a-down.test") {
		t.Fatal(err)
	}
}

func dnsRetrySoon(host string) bool {
	dnsMu.Lock()
	defer dnsMu.Unlock()
	return time.Until(dnsMap[host].no) <= 5*time.Second
}

// Names whose own servers are dead (old trackers) don't make the app believe that all lookups fail.
func TestDeadNamesOnly(t *testing.T) {
	old := dnsAsk
	defer func() { dnsAsk = old; netChanged() }()
	netChanged()
	dnsAsk = func(ctx context.Context, h string) ([]net.IPAddr, error) {
		if !strings.HasSuffix(strings.ToLower(h), "example.com") {
			time.Sleep(time.Second)
		}
		return nil, errors.New("no such host")
	}
	for _, h := range []string{"a-dead.test", "b-dead.test", "c-dead.test", "d-dead.test"} {
		_, _ = lookupIPs(context.Background(), h)
	}
	time.Sleep(50 * time.Millisecond)
	if dnsDown() {
		t.Fatal("dead names taken for a dead name server")
	}
}

// On a VPN at most three lookups run at once, trackers ask for each name once, and a name that
// doesn't exist isn't asked for again and again.
func TestLookupsAreFew(t *testing.T) {
	old := dnsAsk
	defer func() { dnsAsk = old; onVPN.Store(false); netChanged() }()
	netChanged()
	onVPN.Store(true)
	var asks, now, most atomic.Int32
	dnsAsk = func(ctx context.Context, h string) ([]net.IPAddr, error) {
		asks.Add(1)
		n := now.Add(1)
		defer now.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		if strings.HasPrefix(strings.ToLower(h), "gone") {
			return nil, errors.New("no such host")
		}
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.9")}}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = trackerAddr("udp4", "few"+strconv.Itoa(i%20)+".test:1337")
			_, _ = trackerAddr("udp4", "gone"+strconv.Itoa(i%5)+".test:1337")
		}()
	}
	wg.Wait()
	if asks.Load() != 25 || most.Load() > 3 {
		t.Fatalf("%d lookups for 25 names, %d at once", asks.Load(), most.Load())
	}
	a, err := trackerAddr("udp4", "few1.test:1337")
	if err != nil || a.String() != "127.0.0.9:1337" {
		t.Fatal(a, err)
	}
	if _, err := trackerAddr("udp6", "few1.test:1337"); err == nil {
		t.Fatal("an IPv4 address for an IPv6 socket")
	}
}
