//go:build android || mobile

package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// The player screen is the app's (PlayerActivity.kt, libVLC). playEmbedded hands it a job; it
// asks back through playerCall for what only the engine knows: download health ahead of the
// playhead (smart buffering), another quality, preview frames, and it reports the position.

type livePlay struct {
	id  int
	job playJob
	pk  *peeker
}

var (
	playsMu sync.Mutex
	plays   = map[int]*livePlay{}
	playSeq int
)

type playMsg struct {
	ID      int      `json:"id"`
	URL     string   `json:"url"`
	Title   string   `json:"title"`
	Opts    []string `json:"opts"`
	StartMs int64    `json:"startMs"`
	Health  bool     `json:"health"`
	Local   bool     `json:"local"` // a file on the phone
	Quals   []string `json:"quals"`
	QualCur int      `json:"qualCur"`
	Auto    bool     `json:"auto"`
	Private bool     `json:"private"`
}

func registerPlay(job playJob) playMsg {
	playsMu.Lock()
	defer playsMu.Unlock()
	playSeq++
	p := &livePlay{id: playSeq, job: job, pk: newPeeker(job.url, job.title, job.opts)}
	plays[p.id] = p
	m := playMsg{ID: p.id, URL: job.url, Title: job.title, Opts: job.opts, StartMs: job.startMs, Health: job.health != nil,
		Local: len(job.url) > 5 && job.url[:5] == "file:", Quals: job.quals, QualCur: job.qualCur, Auto: job.auto, Private: privateMode.Load()}
	if m.Opts == nil {
		m.Opts = []string{}
	}
	if m.Quals == nil {
		m.Quals = []string{}
	}
	return m
}

func dropPlay(id int) {
	playsMu.Lock()
	p := plays[id]
	delete(plays, id)
	playsMu.Unlock()
	if p != nil {
		p.pk.stop()
		closeRelay(p.job.url)
	}
}

func closePlays() {
	playsMu.Lock()
	ids := make([]int, 0, len(plays))
	for id := range plays {
		ids = append(ids, id)
	}
	playsMu.Unlock()
	for _, id := range ids {
		dropPlay(id)
	}
}

func playEmbedded(job playJob) error {
	m := registerPlay(job)
	if err := bridgeCall("play", m, nil); err != nil {
		dropPlay(m.ID)
		return err
	}
	return nil
}

func playerCall(method string, arg []byte) (any, error) {
	var a struct {
		ID    int     `json:"id"`
		Frac  float64 `json:"frac"`
		Pos   int64   `json:"pos"`
		Len   int64   `json:"len"`
		I     int     `json:"i"`
		Ms    int64   `json:"ms"`
		Have  int64   `json:"have"` // the preview frame the app already shows (its time)
		Quiet bool    `json:"quiet"`
	}
	if err := json.Unmarshal(arg, &a); err != nil {
		return nil, err
	}
	playsMu.Lock()
	p := plays[a.ID]
	playsMu.Unlock()
	if p == nil {
		return nil, errors.New("this video was closed")
	}
	switch method {
	case "health":
		if p.job.health == nil {
			return nil, errors.New("no health")
		}
		rate, ahead, flen, done, cache := p.job.health(a.Frac)
		if a.Len > 0 && flen > 0 && !done {
			// a video that is running short goes before other downloads
			if b := float64(flen) / (float64(a.Len) / 1000); float64(ahead) < b*40 && rate < b*2 {
				yieldUntil.Store(time.Now().Unix() + 10)
			}
		}
		return map[string]any{"rate": rate, "ahead": ahead, "flen": flen, "done": done, "cache": cache}, nil
	case "pos":
		if p.job.onPos != nil && a.Len > 0 && a.Pos > 0 {
			p.job.onPos(a.Pos, a.Len)
		}
		p.pk.length.Store(a.Len)
		return nil, nil
	case "quality":
		if p.job.switchQual == nil {
			return nil, errors.New("this video has one quality")
		}
		j, err := p.job.switchQual(a.I)
		if err != nil {
			return nil, err
		}
		j.startMs, j.onPos = a.Pos, p.job.onPos
		m := registerPlay(j)
		playsMu.Lock()
		n := plays[m.ID]
		playsMu.Unlock()
		n.pk.adopt(p.pk) // the same video: keep the preview frames
		dropPlay(a.ID)
		return m, nil
	case "peek":
		p.pk.length.Store(a.Len)
		p.pk.request(a.Ms)
		t, at := p.pk.nearest(a.Ms)
		out := map[string]any{"at": at, "exact": t != nil && abs64(at-a.Ms) <= max(2000, p.pk.step()), "loading": p.pk.loading(a.Ms)}
		if t != nil && at != a.Have {
			out["jpeg"] = base64.StdEncoding.EncodeToString(t)
		}
		return out, nil
	case "peekEnd":
		p.pk.want.Store(-1)
		return nil, nil
	case "closed":
		// a moment's grace: a position report may still be on its way
		go func() { time.Sleep(2 * time.Second); dropPlay(a.ID) }()
		return nil, nil
	}
	return nil, errors.New("unknown call " + method)
}
