//go:build android || mobile

package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// yt-dlp runs as its own program, with its own name lookups, which often fail on a phone's
// connection. It reaches the network through this small proxy inside the app instead, which
// connects the way the rest of the app does (remembered lookups, see dns_mobile.go). It listens
// on this phone only and wants a password made up at each start.

var (
	ytProxyOnce sync.Once
	ytProxyAddr string
)

func ytProxy() string {
	ytProxyOnce.Do(func() {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return
		}
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		pass := hex.EncodeToString(b)
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("swifttorr:"+pass))
		srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Proxy-Authorization") != want {
				w.Header().Set("Proxy-Authenticate", `Basic realm="SwiftTorr"`)
				http.Error(w, "not allowed", http.StatusProxyAuthRequired)
				return
			}
			if r.Method == http.MethodConnect {
				proxyConnect(w, r)
				return
			}
			proxyPlain(w, r)
		})}
		go func() { _ = srv.Serve(ln) }()
		ytProxyAddr = "http://swifttorr:" + pass + "@" + ln.Addr().String()
	})
	return ytProxyAddr
}

func proxyConnect(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	up, err := cachedDial(ctx, "tcp", r.Host)
	cancel()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer up.Close()
	down, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer down.Close()
	if _, err := down.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, buf); done <- struct{}{} }()
	go func() { _, _ = io.Copy(down, up); done <- struct{}{} }()
	<-done
}

func proxyPlain(w http.ResponseWriter, r *http.Request) {
	if !r.URL.IsAbs() {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.Header.Del("Proxy-Authorization")
	out.Header.Del("Proxy-Connection")
	resp, err := relayClient.Transport.RoundTrip(out)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
