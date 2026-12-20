//go:build !windows

package main

import "errors"

// playEmbedded: the built-in player (libvlc) is only bundled for Windows.
// streamHealth reports download progress around the playhead (see Manager.StreamHealth).
type streamHealth func(frac float64) (rate float64, ahead, flen int64, done bool)

func playEmbedded(url, title string, _ streamHealth) error {
	return errors.New("the built-in player is only available on Windows")
}
