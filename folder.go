package main

import (
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The download folder as the app shows it: what is in it right now (whatever put it there), with
// Play, Open, Show in Explorer, Rename and Move to Recycle Bin. Only items directly in the folder
// are handled, by name; an item a torrent or a web download is still writing is marked in use
// and can't be renamed or recycled.

type FolderEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	Files int    `json:"files,omitempty"` // files inside a folder
	Mod   int64  `json:"mod"`
	Video bool   `json:"video"` // a video file, or a folder holding one
	InUse bool   `json:"inUse"`
}

// partial downloads (yt-dlp, browsers, SwiftTorr's own) are always in use while being written
var partialExt = map[string]bool{".part": true, ".ytdl": true, ".crdownload": true, ".tmp": true}

// listFolder lists dir's top level, newest first. busy names items in use; webBusy marks partial
// files in use (a web download is running).
func listFolder(dir string, busy map[string]bool, webBusy bool) ([]FolderEntry, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := []FolderEntry{}
	for _, de := range des {
		name := de.Name()
		if strings.HasPrefix(name, ".") { // the stream cache, git and other hidden things
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		e := FolderEntry{Name: name, Dir: de.IsDir(), Mod: info.ModTime().Unix(), InUse: busy[name]}
		ext := strings.ToLower(filepath.Ext(name))
		if partialExt[ext] {
			e.InUse = e.InUse || webBusy
		}
		if e.Dir {
			n := 0
			_ = filepath.WalkDir(filepath.Join(dir, name), func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if n++; n > 20000 { // a huge tree: enough for a size
					return filepath.SkipAll
				}
				if fi, err := d.Info(); err == nil {
					e.Size += fi.Size()
				}
				if videoExt[strings.ToLower(filepath.Ext(p))] {
					e.Video = true
				}
				return nil
			})
			e.Files = n
		} else {
			e.Size = info.Size()
			e.Video = videoExt[ext]
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Mod > out[j].Mod })
	return out, nil
}

// folderChild is the path of the item called name directly inside dir; anything else is refused.
func folderChild(dir, name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) || filepath.Base(name) != name {
		return "", errors.New("not an item of the download folder")
	}
	p := filepath.Join(dir, name)
	if filepath.Dir(p) != filepath.Clean(dir) {
		return "", errors.New("not an item of the download folder")
	}
	if _, err := os.Lstat(p); err != nil {
		return "", errors.New("it is no longer in the download folder")
	}
	return p, nil
}

var reBadNameChars = `<>:"/\|?*`

// renameInFolder renames an item of dir; the new name stays in dir and replaces nothing.
func renameInFolder(dir, name, to string) error {
	from, err := folderChild(dir, name)
	if err != nil {
		return err
	}
	to = strings.TrimSpace(to)
	if to == "" || to == "." || to == ".." || strings.ContainsAny(to, reBadNameChars) || strings.TrimRight(to, ". ") != to {
		return errors.New(`a name can't be empty, end in a dot or space, or contain < > : " / \ | ? *`)
	}
	dst := filepath.Join(dir, to)
	if strings.EqualFold(dst, from) && dst != from { // only the letter case changes
		return os.Rename(from, dst)
	}
	if _, err := os.Lstat(dst); err == nil {
		return errors.New("something with that name is already in the folder")
	}
	return os.Rename(from, dst)
}

// bestVideo: the video to play for an item (the file itself, or a folder's biggest video).
func bestVideo(p string) (string, error) {
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		if videoExt[strings.ToLower(filepath.Ext(p))] {
			return p, nil
		}
		return "", errors.New("not a video")
	}
	best, size := "", int64(-1)
	_ = filepath.WalkDir(p, func(f string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !videoExt[strings.ToLower(filepath.Ext(f))] {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.Size() > size {
			best, size = f, fi.Size()
		}
		return nil
	})
	if best == "" {
		return "", errors.New("no video in this folder")
	}
	return best, nil
}

// fileURL is a local file's address for the player.
func fileURL(p string) string {
	return (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(p)}).String()
}
