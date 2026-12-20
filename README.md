<p align="center"><img src="assets/logo-256.png" width="128" alt="SwiftTorr logo"></p>

<h1 align="center">SwiftTorr</h1>
<p align="center">Search, press Play, watch. A light, fast torrent app for Windows with its own built-in video player.</p>

## Download
**[Download SwiftTorr for Windows (zip)](https://github.com/Aryan221224/swifttorr/releases/latest/download/SwiftTorr-windows-x64.zip)**: unzip anywhere and run `SwiftTorr.exe` (Windows 10/11, 64-bit). No installer.

- The zip holds `SwiftTorr.exe` and the `vlc` folder with the built-in player. Keep them together.
- `SwiftTorr.exe` alone also works, without the built-in player: Play then opens the VLC app if it is installed.
- The exe is unsigned, so Windows SmartScreen may warn on first run: click *More info*, then *Run anyway*.
- All releases: https://github.com/Aryan221224/swifttorr/releases

## What it does
**Search and play**
- Search screen in a macOS-style design: type a name, pick Videos / Everything / Music / Software / Books, and press **Play** on any video result.
- Each result shows its quality (4K, 1080p, 720p, SD), tags (Dolby Vision, HDR, REMUX, HEVC, Atmos, and a warning on CAM copies), how fast it will download (seed health) and roughly what connection speed it needs.
- Filter by quality, sort by fastest, smallest, best quality or newest; recent searches are one click away.
- Sources (all on by default): The Pirate Bay (direct and via the Knaben mirror), 1337x, LimeTorrents, RuTracker (via Knaben), Kickass, BitSearch, Rutor, YTS, Nyaa, Tokyo Toshokan, Torrents-CSV and Internet Archive. Switch *All sources* off for a faster Pirate-Bay-only search.
- **Safe search** (on by default, like TorrDroid) hides results the sources file as adult content and says how many were hidden. Turned off — from the search screen or Settings — nothing is filtered: adult categories are searched as well (The Pirate Bay's and Kickass's adult sections, Nyaa's adult index and XXXClub), and every result shows with the same quality tags and Play button, marked 18+.
- *Watch for it*: keeps searching in the background until something turns up, then notifies you or downloads it.

**Play and Download are separate**
- **Play** streams and saves nothing: only the part being watched is fetched, into a rolling cache of at most 2 GB (adjustable in Settings) whatever the size of the film, and it is deleted after playback. Streams never show up as downloads.
- **↓ Download** is the only way a file is kept. Pressing it on something you are streaming turns it into a normal, full download.

**My Library**
- Bookmark any video result to stream it later; it is not downloaded.
- *Continue watching*: the player remembers where you stopped and resumes there (Start over is one click away).

**Built-in player** (VLC's engine, libvlc)
- Plays almost any format, including 4K HEVC / HDR / Dolby Vision, TrueHD and DTS, with hardware decoding.
- Smart buffering: if your connection is slower than the video, the player waits once, shows how long, and then plays to the end without stopping. Press Space to start anyway.
- **Timeline peek**: hover or drag on the seek bar to see the frame there. The nearest frame already known shows instantly, and the exact one replaces it as soon as it arrives; in the background a storyboard fills the whole timeline, using only bandwidth playback doesn't need. Frames are kept, so a film opened again has its peek straight away. HDR and Dolby Vision frames are tone-mapped.
- Seek bar that shows what is already downloaded, ±10 s, volume, audio and subtitle tracks, fullscreen with an auto-hiding bar.
- Keys: Space play/pause · ←/→ 5 s (Shift 30 s, Ctrl 60 s) · ↑/↓ volume · M mute · F fullscreen · A / S next audio / subtitle track.

**Downloads**
- Magnet links, `.torrent` files and URLs; drag and drop, or Ctrl+V anywhere.
- Choose files, sequential download, queue, speed limits, seeding control, resume after restart.
- DHT, PEX, LAN discovery, uTP + TCP, protocol encryption, UPnP / NAT-PMP.
- Tray icon, start with Windows, default app for `magnet:` links and `.torrent` files, keeps the PC awake while downloading.
- Local-only web server (127.0.0.1) protected by a secret token and a Host check.

## Streaming, honestly
A stream can only play smoothly if the download keeps up with the video's bitrate. A 2 GB 1080p film needs about 2–3 Mbit/s; a 90 GB 4K Blu-ray remux needs about 140 Mbit/s from the swarm. SwiftTorr fetches the next ~3 s at the playhead first and the following ~12 s next, ahead of everything else; on a jump it cancels what peers were still sending for the old position, and when one slow peer holds up the playhead it hands its blocks to faster ones. It keeps a read-ahead of up to ~90 s of video inside the rolling cache, grabs the container index at the end of the file early, opens up to 200 peer connections for a stream, and, when the line is too slow, buffers as much as the cache allows up front instead of stalling again and again. A bigger streaming cache in Settings means fewer pauses on a slow line.

## Build
```
go test ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o SwiftTorr.exe .
```
`third_party/anacrolix-torrent` is anacrolix/torrent v1.66.2 (MPL-2.0) with one added file, `swifttorr-cancel.go` (cancelling stale block requests without dropping peers), used through a `replace` in go.mod. No cgo: libvlc is loaded at run time. For the built-in player, put a `vlc` folder next to the exe holding `libvlc.dll`, `libvlccore.dll` and `plugins\` from a 64-bit VLC 3.x install (run `vlc-cache-gen.exe plugins` after trimming plugins). Without it, SwiftTorr uses an installed VLC if it finds one.

## Notes
- Data lives in `%APPDATA%\SwiftTorr` (state, `.torrent` copies, log).
- Only download and share content you have the right to. Search results come from third-party sites.

## License
SwiftTorr is MIT licensed. The built-in player uses [VLC / libvlc](https://www.videolan.org/vlc/libvlc.html) by VideoLAN, licensed under the LGPL 2.1 or later; its license (`vlc\COPYING.txt`) ships in the release zip and its source is available at https://code.videolan.org/videolan/vlc.
