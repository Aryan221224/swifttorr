//go:build mobile && !android

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// The Android build of SwiftTorr for a PC, to test its UI and API in a browser: what the phone
// would do is printed and kept in <data>/bridge.log.

func setupMobileNet() {}

func main() {
	data := flag.String("data", "mobile-dev", "data directory")
	port := flag.Int("port", 7676, "port")
	flag.Parse()
	dir, _ := filepath.Abs(*data)
	store := filepath.Join(dir, "storage")
	_ = os.MkdirAll(filepath.Join(store, "Movies"), 0o755)
	_ = os.MkdirAll(filepath.Join(store, "Download", "SwiftTorr"), 0o755)
	logF, _ := os.OpenFile(filepath.Join(dir, "bridge.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	var mu sync.Mutex
	info := map[string]any{"autostart": false, "notifications": true, "allFiles": true, "battery": false, "vlc": true, "brave": true, "sdk": 34, "device": "PC test",
		"storages": []map[string]string{{"name": "Internal storage", "path": store}}}
	bridge = func(method string, arg []byte) []byte {
		mu.Lock()
		defer mu.Unlock()
		if method != "status" && method != "info" {
			fmt.Fprintf(logF, "%s %s\n", method, arg)
		}
		switch method {
		case "info":
			b, _ := json.Marshal(info)
			return b
		case "do":
			var a map[string]any
			_ = json.Unmarshal(arg, &a)
			switch a["what"] {
			case "autostart":
				info["autostart"] = a["on"]
			case "battery":
				info["battery"] = true
			case "paste":
				return []byte(`{"text":"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=pasted"}`)
			}
		}
		return nil
	}
	yt, _ := exec.LookPath("yt-dlp")
	ytScript = yt
	st, err := startMobile(mobileConfig{ConfigDir: filepath.Join(dir, "config"), DownloadDir: filepath.Join(store, "Download", "SwiftTorr"),
		StreamDir: filepath.Join(dir, "stream"), RuntimeDir: filepath.Join(dir, "runtime"), Port: *port, Version: "dev"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("http://127.0.0.1:%d/#t=%s\n", st.Port, st.Token)
	select {}
}
