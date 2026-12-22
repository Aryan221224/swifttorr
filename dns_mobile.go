//go:build android || mobile

package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/tracker/udp"
)

// Name lookups on phones can take seconds (a sleeping radio, a VPN's name server) and fail when
// many go out at once, as in a search over dozens of sites. The app remembers the answers of the
// phone's own resolver while it runs: a name is looked up once, by one request however many wait
// for it, and an older answer still serves when a new lookup fails.

const (
	dnsFresh = 10 * time.Minute
	dnsKeep  = 24 * time.Hour
)

type dnsEntry struct {
	ips  []net.IPAddr
	at   time.Time
	busy chan struct{} // closed when the lookup in progress ends
	err  error
	no   time.Time // until then err stands, without asking again
}

var (
	dnsMu  sync.Mutex
	dnsMap = map[string]*dnsEntry{}
	// one lookup at the phone's resolver
	dnsAsk = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		if onVPN.Load() { // one question (IPv4) instead of two
			ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
			out := make([]net.IPAddr, len(ips))
			for i, ip := range ips {
				out[i].IP = ip
			}
			return out, err
		}
		return net.DefaultResolver.LookupIPAddr(ctx, host)
	}
	dnsRoom    = make(chan struct{}, 8) // at once; more makes the name server of a phone's VPN give up
	dnsRoomVPN = make(chan struct{}, 3)
	dialRoom   = make(chan struct{}, 24)
)

var dnsHedge = []time.Duration{1200 * time.Millisecond, 2500 * time.Millisecond}

// dnsLost counts lookups in a row that nobody answered. After a few the name server is down, not
// unlucky, and asking twice would only add to its load.
var dnsLost atomic.Int32

var (
	onVPN       atomic.Bool
	dnsOff      atomic.Bool // the phone has internet, but its name server (often a VPN's) answers nothing
	dnsProbing  atomic.Bool
	dnsWait     = 4500 * time.Millisecond // the phone's resolver gives up after 5 to 6 seconds
	dnsProbeGap = 4 * time.Second
)

var errNoLookup = errors.New("the phone's name server isn't answering")

func dnsDown() bool { return dnsOff.Load() }

// dnsAnswered asks for a name that can't be remembered anywhere: "no such name" is an answer.
func dnsAnswered() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	t0 := time.Now()
	_, err := dnsAsk(ctx, "swt"+strconv.FormatInt(time.Now().UnixNano()%1e9, 36)+".example.com")
	return err == nil || time.Since(t0) < dnsWait
}

// dnsProbe finds out whether the name server is down, and if so waits until it is back. Meanwhile
// the app looks nothing else up: Cloudflare's VPN app, for one, queues every question it can't
// answer, thousands of them, and more of them would keep it stuck.
func dnsProbe() {
	if !dnsProbing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer dnsProbing.Store(false)
		for !dnsAnswered() {
			dnsOff.Store(true)
			time.Sleep(dnsProbeGap)
		}
		dnsLost.Store(0)
		dnsOff.Store(false)
	}()
}

// netChanged: another network took over, or the VPN went on or off; what failed may work now.
func netChanged() {
	dnsLost.Store(0)
	dnsOff.Store(false)
	dnsMu.Lock()
	for _, e := range dnsMap {
		e.no = time.Time{}
	}
	dnsMu.Unlock()
}

// askAgain looks host up and, when no answer comes soon (the question or the answer got lost,
// which the phone's resolver only notices after 5 to 6 seconds), asks again beside it; the first
// good answer counts. The name is spelt with other capitals each time, which means the same to a
// name server but keeps the resolver from making the new question wait for the lost one.
func askAgain(ctx context.Context, host string) ([]net.IPAddr, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type res struct {
		ips []net.IPAddr
		err error
	}
	ch := make(chan res, len(dnsHedge)+1)
	ask := func(n int) {
		b := []byte(host)
		k := 0
		for i, c := range b {
			if c >= 'a' && c <= 'z' {
				if k < n {
					b[i] = c - 32
				}
				k++
			}
		}
		go func() { ips, err := dnsAsk(ctx, string(b)); ch <- res{ips, err} }()
	}
	ask(0)
	asked, failed := 1, 0
	var last error
	t0 := time.Now()
	tm := time.NewTimer(dnsHedge[0])
	defer tm.Stop()
	for {
		select {
		case r := <-ch:
			if r.err == nil && len(r.ips) > 0 {
				dnsLost.Store(0)
				return r.ips, nil
			}
			last = r.err
			// a quick no is an answer; a slow one means that nobody answered
			if failed++; time.Since(t0) >= 900*time.Millisecond && failed == asked {
				if dnsLost.Add(1) >= 3 {
					dnsProbe()
				}
				return nil, last
			} else if time.Since(t0) < 900*time.Millisecond {
				return nil, last
			}
		case <-tm.C:
			if dnsLost.Load() >= 4 {
				continue
			}
			ask(asked)
			if asked < len(dnsHedge) {
				tm.Reset(dnsHedge[asked])
			}
			asked++
		case <-ctx.Done():
			if last == nil {
				last = ctx.Err()
			}
			return nil, last
		}
	}
}

// dnsKnown: host can be reached without a new lookup.
func dnsKnown(host string) bool {
	dnsMu.Lock()
	defer dnsMu.Unlock()
	e := dnsMap[host]
	return e != nil && len(e.ips) > 0 && time.Since(e.at) < dnsKeep
}

func lookupIPs(ctx context.Context, host string) ([]net.IPAddr, error) {
	dnsMu.Lock()
	e := dnsMap[host]
	if e == nil {
		e = &dnsEntry{}
		dnsMap[host] = e
	}
	age := time.Since(e.at)
	if len(e.ips) > 0 && age < dnsFresh {
		ips := e.ips
		dnsMu.Unlock()
		return ips, nil
	}
	if len(e.ips) == 0 && time.Now().Before(e.no) {
		err := e.err
		dnsMu.Unlock()
		return nil, err
	}
	if dnsDown() {
		old := e.ips
		dnsMu.Unlock()
		if len(old) > 0 && age < dnsKeep {
			return old, nil
		}
		return nil, errNoLookup
	}
	if e.busy == nil {
		done := make(chan struct{})
		e.busy = done
		go func() {
			room := dnsRoom
			if onVPN.Load() {
				room = dnsRoomVPN
			}
			room <- struct{}{}
			t0 := time.Now()
			c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			ips, err := []net.IPAddr(nil), errNoLookup
			if !dnsDown() { // it may have gone down while this one waited its turn
				ips, err = askAgain(c, host)
			}
			cancel()
			<-room
			dnsMu.Lock()
			if err == nil && len(ips) > 0 {
				e.ips, e.at, e.err = ips, time.Now(), nil
			} else {
				e.err = err
				if err != errNoLookup && time.Since(t0) < 900*time.Millisecond { // no such name
					e.no = time.Now().Add(2 * time.Minute)
				} else {
					e.no = time.Now().Add(5 * time.Second)
				}
			}
			e.busy = nil
			dnsMu.Unlock()
			close(done)
		}()
	}
	busy := e.busy
	old := e.ips
	if age > dnsKeep {
		old = nil
	}
	dnsMu.Unlock()
	if len(old) > 0 { // usable: the new answer is for the next time
		return old, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-busy:
	}
	dnsMu.Lock()
	defer dnsMu.Unlock()
	if len(e.ips) > 0 {
		return e.ips, nil
	}
	if e.err != nil {
		return nil, e.err
	}
	return nil, &net.DNSError{Err: "no address", Name: host, IsNotFound: true}
}

var plainDialer = &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}

// cachedDial connects like net.Dialer, with remembered lookups: it tries the addresses one after
// the other, starting the next after a short while (so a dead IPv6 path costs little).
func cachedDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || net.ParseIP(host) != nil {
		return plainDialer.DialContext(ctx, network, addr)
	}
	ips, err := lookupIPs(ctx, host)
	if err != nil {
		return nil, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	if len(ips) > 6 {
		ips = ips[:6]
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res, len(ips))
	next := make(chan struct{}, len(ips))
	started, failed := 0, 0
	start := func() {
		if started >= len(ips) {
			return
		}
		ip := ips[started]
		started++
		go func() {
			select {
			case dialRoom <- struct{}{}:
			case <-ctx.Done():
				ch <- res{nil, ctx.Err()}
				return
			}
			c, err := plainDialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			<-dialRoom
			ch <- res{c, err}
		}()
		time.AfterFunc(300*time.Millisecond, func() { next <- struct{}{} })
	}
	start()
	var firstErr error
	for {
		select {
		case <-next:
			start()
		case r := <-ch:
			if r.err == nil {
				left := started - failed - 1
				go func() { // late winners are closed
					for ; left > 0; left-- {
						if x := <-ch; x.c != nil {
							x.c.Close()
						}
					}
				}()
				return r.c, nil
			}
			if firstErr == nil {
				firstErr = r.err
			}
			if failed++; failed == len(ips) {
				dnsMu.Lock() // the addresses may be out of date
				if e := dnsMap[host]; e != nil && ctx.Err() == nil {
					e.at = time.Time{}
					e.ips = nil
				}
				dnsMu.Unlock()
				return nil, firstErr
			}
			start()
		}
	}
}

// trackerAddr is net.ResolveUDPAddr with remembered lookups; trackers get a packet every few seconds.
func trackerAddr(network, addr string) (*net.UDPAddr, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || net.ParseIP(host) != nil {
		return net.ResolveUDPAddr(network, addr)
	}
	pn, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ips, err := lookupIPs(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		v4 := ip.IP.To4() != nil
		if network == "udp4" && !v4 || network == "udp6" && v4 {
			continue
		}
		return &net.UDPAddr{IP: ip.IP, Port: int(pn), Zone: ip.Zone}, nil
	}
	return nil, &net.DNSError{Err: "no suitable address", Name: host, IsNotFound: true}
}

// dhtStart is where the DHT begins on a phone; the names are looked up one after the other.
func dhtStart() ([]dht.Addr, error) {
	var out []dht.Addr
	for _, hp := range dht.DefaultGlobalBootstrapHostPorts {
		if a, err := trackerAddr("udp", hp); err == nil {
			out = append(out, dht.NewAddr(a))
		}
	}
	if len(out) == 0 {
		return nil, errNoLookup
	}
	return out, nil
}

func tuneMobileLookups(cfg *torrent.ClientConfig) {
	cfg.TrackerDialContext = cachedDial
	cfg.HTTPDialContext = cachedDial
	cfg.DhtStartingNodes = func(network string) dht.StartingNodesGetter { return dhtStart }
	udp.Resolve = trackerAddr
}

func setupMobileHTTP() {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t.DialContext = cachedDial
		t.MaxIdleConnsPerHost = 4
		t.TLSHandshakeTimeout = 12 * time.Second
	}
	if t, ok := relayClient.Transport.(*http.Transport); ok {
		t.DialContext = cachedDial
		t.TLSHandshakeTimeout = 12 * time.Second
	}
}
