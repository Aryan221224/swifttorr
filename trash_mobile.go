//go:build android || mobile

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Android has no recycle bin for files in general, so the app keeps its own: a hidden folder in
// the download folder. Items can be restored or deleted for good, and go by themselves after 30
// days. Each item sits in its own folder named "<unix time>-<n>", so names never clash.

const trashDays = 30

type TrashItem struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	Files int    `json:"files"`
	When  int64  `json:"when"`
}

func trashDir(dir string) string { return filepath.Join(dir, ".trash") }

func recyclePath(p string) error {
	root := trashDir(filepath.Dir(p))
	var box string
	for n := 0; ; n++ {
		box = filepath.Join(root, fmt.Sprintf("%d-%d", time.Now().Unix(), n))
		if _, err := os.Lstat(box); err != nil {
			break
		}
	}
	if err := os.MkdirAll(box, 0o755); err != nil {
		return errors.New("couldn't move it to the recycle bin: " + errText(err))
	}
	if err := os.Rename(p, filepath.Join(box, filepath.Base(p))); err != nil {
		_ = os.Remove(box)
		return errors.New("couldn't move it to the recycle bin: " + errText(err))
	}
	return nil
}

// errText is an error without the path (which only repeats what the user is looking at).
func errText(err error) string {
	var pe *os.PathError
	var le *os.LinkError
	switch {
	case errors.Is(err, os.ErrPermission):
		return "the app isn't allowed to change this file (it was put there by another app: turn on All files access in Settings)"
	case errors.As(err, &pe):
		return pe.Err.Error()
	case errors.As(err, &le):
		return le.Err.Error()
	}
	return err.Error()
}

func trashTime(id string) int64 {
	n, _ := strconv.ParseInt(strings.SplitN(id, "-", 2)[0], 10, 64)
	return n
}

func listTrash(dir string) []TrashItem {
	out := []TrashItem{}
	boxes, _ := os.ReadDir(trashDir(dir))
	for _, b := range boxes {
		es, err := listFolder(filepath.Join(trashDir(dir), b.Name()), nil, false)
		if err != nil || len(es) == 0 {
			continue
		}
		e := es[0]
		out = append(out, TrashItem{ID: b.Name(), Name: e.Name, Dir: e.Dir, Size: e.Size, Files: e.Files, When: trashTime(b.Name())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].When > out[j].When })
	return out
}

func trashAction(dir, action, id string) error {
	if action == "empty" {
		return os.RemoveAll(trashDir(dir))
	}
	box, err := folderChild(trashDir(dir), id)
	if err != nil {
		return errors.New("it is no longer in the recycle bin")
	}
	switch action {
	case "delete":
		return os.RemoveAll(box)
	case "restore":
		des, err := os.ReadDir(box)
		if err != nil || len(des) == 0 {
			return errors.New("it is no longer in the recycle bin")
		}
		name := des[0].Name()
		to := filepath.Join(dir, name)
		ext := filepath.Ext(name)
		if des[0].IsDir() {
			ext = ""
		}
		for n := 2; ; n++ { // never over something that has the name now
			if _, err := os.Lstat(to); err != nil {
				break
			}
			to = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext))
		}
		if err := os.Rename(filepath.Join(box, name), to); err != nil {
			return errors.New("couldn't restore it: " + errText(err))
		}
		return os.RemoveAll(box)
	}
	return errors.New("unknown action")
}

func purgeTrash(dir string) {
	boxes, _ := os.ReadDir(trashDir(dir))
	for _, b := range boxes {
		if t := trashTime(b.Name()); t > 0 && time.Since(time.Unix(t, 0)) > trashDays*24*time.Hour {
			_ = os.RemoveAll(filepath.Join(trashDir(dir), b.Name()))
		}
	}
}
