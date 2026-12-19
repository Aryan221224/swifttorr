package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"fyne.io/systray"
)

const appName = "SwiftTorr"

var (
	flagPort       = flag.Int("port", 7676, "local UI port")
	flagBackground = flag.Bool("background", false, "start in the tray without opening a window")
	flagNoTray     = flag.Bool("no-tray", false, "headless mode (no tray icon, no window)")
	flagCfg        = flag.String("config", "", "config directory (default: user config dir)")
)

func main() {
	flag.Parse()
	cfgDir := *flagCfg
	if cfgDir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			d = "."
		}
		cfgDir = filepath.Join(d, appName)
	}
	_ = os.MkdirAll(cfgDir, 0o755)
	if lf, err := os.OpenFile(filepath.Join(cfgDir, "swifttorr.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(lf)
	}
	token := loadToken(cfgDir)
	base := fmt.Sprintf("http://127.0.0.1:%d", *flagPort)
	uiURL := base + "/#t=" + token

	// Second launch (double-clicked magnet link / .torrent): hand over to the running instance.
	if forwardToRunning(base, token, flag.Args(), !*flagBackground && !*flagNoTray) {
		return
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *flagPort))
	if err != nil {
		log.Fatalf("cannot listen on port %d: %v", *flagPort, err)
	}
	mgr, err := NewManager(cfgDir, false)
	if err != nil {
		log.Fatalf("start: %v", err)
	}
	mgr.OnNotify = toast

	quitCh := make(chan struct{})
	var quitOnce = make(chan struct{}, 1)
	doQuit := func() {
		select {
		case quitOnce <- struct{}{}:
			close(quitCh)
			if !*flagNoTray {
				systray.Quit()
			}
		default:
		}
	}
	srv := &Server{m: mgr, token: token, port: *flagPort, show: func() { openURLApp(uiURL) }, quit: doQuit}
	go func() { log.Println("serve:", srv.Serve(ln)) }()

	for _, a := range flag.Args() {
		addArg(mgr, a)
	}

	// keep the PC awake while something downloads (must stay on one OS thread)
	awake := make(chan bool, 4)
	go func() {
		runtime.LockOSThread()
		for on := range awake {
			keepAwake(on)
		}
	}()
	var tip func(string)
	go func() {
		was := false
		for {
			select {
			case <-quitCh:
				return
			case <-time.After(time.Second):
			}
			dl, down, up, fin := mgr.Pulse()
			if dl != was {
				was = dl
				awake <- dl
			}
			for _, n := range fin {
				toast("Download complete", n)
			}
			if tip != nil {
				tip(fmt.Sprintf("%s  ↓ %s/s  ↑ %s/s", appName, human(down), human(up)))
			}
		}
	}()

	if !*flagBackground && !*flagNoTray {
		openURLApp(uiURL)
	}
	fmt.Println(uiURL)

	if *flagNoTray {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		select {
		case <-sig:
		case <-quitCh:
		}
		mgr.Close()
		return
	}

	systray.Run(func() {
		systray.SetIcon(makeICO())
		systray.SetTitle(appName)
		systray.SetTooltip(appName)
		tip = systray.SetTooltip
		mOpen := systray.AddMenuItem("Open SwiftTorr", "")
		mDir := systray.AddMenuItem("Open downloads folder", "")
		systray.AddSeparator()
		mPause := systray.AddMenuItem("Pause all", "")
		mResume := systray.AddMenuItem("Resume all", "")
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("Quit", "")
		go func() {
			for {
				select {
				case <-mOpen.ClickedCh:
					openURLApp(uiURL)
				case <-mDir.ClickedCh:
					_ = openPath(mgr.DownloadDir(), false)
				case <-mPause.ClickedCh:
					mgr.PauseAll(true)
				case <-mResume.ClickedCh:
					mgr.PauseAll(false)
				case <-mQuit.ClickedCh:
					doQuit()
					return
				}
			}
		}()
	}, func() {
		mgr.Close()
	})
}

func addArg(mgr *Manager, a string) {
	if _, err := mgr.AddURL(a); err != nil && err.Error() != "already added" {
		log.Printf("add %q: %v", a, err)
	}
}

// forwardToRunning returns true if another instance is already running (and handled our args).
func forwardToRunning(base, token string, args []string, show bool) bool {
	cl := &http.Client{Timeout: 3 * time.Second}
	do := func(method, path, ctype string, body io.Reader) (*http.Response, error) {
		req, _ := http.NewRequest(method, base+path, body)
		req.Header.Set("X-Token", token)
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		return cl.Do(req)
	}
	resp, err := do("GET", "/api/ping", "", nil)
	if err != nil || resp.StatusCode != 200 {
		return false
	}
	resp.Body.Close()
	for _, a := range args {
		if strings.HasSuffix(strings.ToLower(a), ".torrent") && !strings.HasPrefix(a, "http") {
			if b, err := os.ReadFile(a); err == nil {
				if r, err := do("POST", "/api/add-file", "application/x-bittorrent", bytes.NewReader(b)); err == nil {
					r.Body.Close()
				}
			}
			continue
		}
		body := fmt.Sprintf(`{"URI":%q}`, a)
		if r, err := do("POST", "/api/add", "application/json", strings.NewReader(body)); err == nil {
			r.Body.Close()
		}
	}
	if show {
		if r, err := do("POST", "/api/system", "application/json", strings.NewReader(`{"Action":"show"}`)); err == nil {
			r.Body.Close()
		}
	}
	return true
}

func human(b float64) string {
	u := []string{"B", "KB", "MB", "GB"}
	i := 0
	for b >= 1024 && i < len(u)-1 {
		b /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", b, u[i])
	}
	return fmt.Sprintf("%.1f %s", b, u[i])
}

// makeICO draws a small round icon with a down arrow and wraps the PNG in an ICO container.
func makeICO() []byte {
	const n = 32
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	c := float64(n-1) / 2
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			d := math.Hypot(float64(x)-c, float64(y)-c)
			if d <= 15 {
				t := float64(y) / n
				img.Set(x, y, color.NRGBA{uint8(20 + 30*t), uint8(120 + 40*t), uint8(235 - 40*t), 255})
			}
			// arrow: shaft + head
			dx := math.Abs(float64(x) - c)
			if (dx <= 2.2 && y >= 7 && y <= 17) || (y >= 15 && y <= 24 && dx <= float64(24-y)+0.5) {
				img.Set(x, y, color.NRGBA{255, 255, 255, 255})
			}
		}
	}
	var pb bytes.Buffer
	_ = png.Encode(&pb, img)
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, 1})
	out.Write([]byte{n, n, 0, 0})
	_ = binary.Write(&out, binary.LittleEndian, [2]uint16{1, 32})
	_ = binary.Write(&out, binary.LittleEndian, uint32(pb.Len()))
	_ = binary.Write(&out, binary.LittleEndian, uint32(22))
	out.Write(pb.Bytes())
	return out.Bytes()
}
