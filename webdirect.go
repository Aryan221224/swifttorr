package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// directDownload saves a progressive web video (an MP4 file SwiftTorr found itself) to path,
// with the headers and cookies its server wants, reporting progress like a yt-dlp download.
// The file is written as path+".part" and renamed when complete.
func directDownload(ctx context.Context, d *WebDownload, s *webStream, path string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
	if err != nil {
		return err
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	if s.Cookies != "" {
		req.Header.Set("Cookie", s.Cookies)
	}
	resp, err := relayClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return fmt.Errorf("the video server answered HTTP %d", resp.StatusCode)
	}
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
		return errOpenInBrowser
	}
	if _, err := os.Stat(path); err == nil { // don't overwrite: "name (2).mp4"
		base := strings.TrimSuffix(path, ".mp4")
		for i := 2; ; i++ {
			if p := fmt.Sprintf("%s (%d).mp4", base, i); !fileExists(p) {
				path = p
				break
			}
		}
	}
	f, err := os.Create(path + ".part")
	if err != nil {
		return err
	}
	total := resp.ContentLength
	var got int64
	start, last := time.Now(), time.Now()
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				os.Remove(path + ".part")
				return werr
			}
			got += int64(n)
		}
		if time.Since(last) > 500*time.Millisecond || rerr != nil {
			last = time.Now()
			speed := float64(got) / time.Since(start).Seconds()
			wdMu.Lock()
			d.Speed = fmtRate(speed)
			if total > 0 {
				d.Progress = float64(got) / float64(total)
				if speed > 0 {
					d.ETA = (time.Duration(float64(total-got)/speed) * time.Second).Round(time.Second).String()
				}
			}
			wdMu.Unlock()
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			os.Remove(path + ".part")
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(path + ".part")
		return err
	}
	if total > 0 && got < total {
		os.Remove(path + ".part")
		return fmt.Errorf("the download stopped at %d of %d bytes", got, total)
	}
	if err := os.Rename(path+".part", path); err != nil {
		return err
	}
	wdMu.Lock()
	d.Path = path
	wdMu.Unlock()
	return nil
}

func fmtRate(bps float64) string {
	switch {
	case bps >= 1<<20:
		return fmt.Sprintf("%.1f MiB/s", bps/(1<<20))
	case bps >= 1<<10:
		return fmt.Sprintf("%.0f KiB/s", bps/(1<<10))
	}
	return fmt.Sprintf("%.0f B/s", bps)
}
