# SwiftTorr

A tiny, fast torrent client for Windows. One ~18 MB `.exe`, no installer, no Electron, ~23 MB RAM idle.

## Download
**[Download SwiftTorr.exe (latest)](https://github.com/Aryan221224/swifttorr/releases/latest/download/SwiftTorr.exe)**: a single file, no installer. Double-click to run (Windows 10/11, 64-bit). Needs Microsoft Edge or Chrome, which Windows already has, for the app window.
The exe is unsigned, so Windows SmartScreen may warn on first run: click *More info*, then *Run anyway*. All releases: https://github.com/Aryan221224/swifttorr/releases

Built in Go on [anacrolix/torrent](https://github.com/anacrolix/torrent) with a macOS-style web UI served from the exe and shown in an Edge/Chrome app window.

## Features
- Magnet links, `.torrent` files and `.torrent` URLs; drag and drop, or press **Ctrl+V** anywhere to add a magnet
- Built-in search tuned to match TorrDroid: The Pirate Bay results sorted by seeders (direct, plus a Knaben mirror that works when apibay is blocked), with an optional **More sources** switch (1337x, LimeTorrents, YTS, Nyaa, Torrents-CSV, Internet Archive)
- **Torrent type** filter (audio / video / ebook / software) and **watched searches**: set a retry interval and SwiftTorr keeps searching in the background until something turns up, then notifies you or, with *Download if available*, adds the top result (most seeders)
- Choose individual files, sequential download, **stream while downloading** (browser, VLC, mpv)
- Queue, speed limits, seeding control, resume after restart
- DHT, PEX, LAN discovery, uTP + TCP, protocol encryption, UPnP / NAT-PMP
- Windows tray icon, start with Windows, default handler for `magnet:` links and `.torrent` files, keeps the PC awake while downloading
- Local-only web server (127.0.0.1) protected by a secret token and Host check

## Speed tuning
100 connections per torrent, 50 dials/s, large peer reserve and unverified-data window, multi-core hashing, fresh public tracker list at startup.
In a synthetic benchmark (160 slow peers) this was ~76% faster than the library defaults. Run it yourself: `BENCH=1 ABLATE=1 go test -run TestBench -v`.

## Build
```
go test ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o SwiftTorr.exe .
```
Prebuilt exe: see Releases. It is unsigned, so SmartScreen will warn (More info, Run anyway).

## Notes
- Data lives in `%APPDATA%\SwiftTorr` (state, `.torrent` copies, log).
- Only download and share content you have the right to. Search results come from third-party sites.
- Tested on Linux (engine, API, security guards); the Windows-specific parts (tray, toast, file association, autostart, folder picker) need testing on a real PC.

MIT licensed.
