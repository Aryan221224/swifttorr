//go:build !android && !mobile

package main

// mobileBuild is true in the Android app (and its test build): see mobile.go.
const mobileBuild = false

var mobileDefaults func(*Settings)

// streamFirst: other downloads make room for a video that runs short (Android).
func streamFirst() bool { return false }

var checkDownloadDir = func(string) error { return nil }
