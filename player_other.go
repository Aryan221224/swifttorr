//go:build !windows && !android && !mobile

package main

import "errors"

// playEmbedded: the built-in player (libvlc) is only bundled for Windows.
func playEmbedded(_ playJob) error {
	return errors.New("the built-in player is only available on Windows")
}
