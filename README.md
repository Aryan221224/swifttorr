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
- **Adult content** (Settings, off by default) is the master switch for everything 18+. Off: no adult source is searched — not the adult torrent sections and indexes, not the web video sites — no adult result is shown, and web videos can't be played or downloaded, whatever Safe search says. On: Safe search decides.
- **Safe search** (on by default, like TorrDroid) hides results the sources file as adult content and says how many were hidden. With Adult content on and Safe search turned off — from the search screen or Settings — nothing is filtered: adult categories are searched as well (The Pirate Bay's and Kickass's adult sections, Nyaa's adult index and XXXClub), and every result shows with the same quality tags and Play button, marked 18+.
- **Web videos** (Adult content on, Safe search off): SwiftTorr also searches adult video sites — Eporner and RedTube (through their APIs), xHamster, the TXXX family (TXXX, HClips, HotMovs, Upornia, HDZog, TubePornClassic and VXXX, through their shared search API), XVideos, XNXX, PornTrex, TNAFlix, YouJizz, SunPorno, ZenPorn, NoodleMagazine, ThisVid, FreeusePorn, FPO, Fapality, PornZog, PlayVids, Tube8, JosPorn, Mat6tube, DrTuber, PornFlip, Rule34Video, Nuvid and HypnoPorn — and shows them with thumbnails, duration, quality and views. The same video posted on several sites is grouped and its **full-length cut is listed first**; shorter copies and clips are marked *Short version*. Private videos (friends-only uploads) are left out. Results whose titles or page addresses say the people in them did not consent (filmed in secret, forced, shared without consent) or are under age are never shown. Torrent results appear first; web videos are added as the sites answer.
  - **Play** opens the video in the built-in player (with timeline peek), **↓** downloads it into your download folder as `Title [Source].ext`. The stream is found with [yt-dlp](https://github.com/yt-dlp/yt-dlp) or, for sites yt-dlp can't read (Tube8, JosPorn, Mat6tube, NoodleMagazine — with Mat6tube as its fallback when it is slow — DrTuber, Nuvid, PornFlip, Rule34Video, PornZog, HypnoPorn), by SwiftTorr's own page reader, which reads the site's player config and follows the player a page embeds from a video host. Each stream is checked before it plays.
  - **Quality**: *Web video quality* in Settings (Auto, 4K, 1080p, 720p, 480p, 360p) applies to Play and ↓. **Auto** plays the site's adaptive HLS playlist when it has one, so the player follows your connection, and otherwise the best file; a fixed size plays that size or the nearest smaller one. *⋯ → Play in quality…* lists the qualities a video actually offers, to play or download one of them, and while it plays the player's **Quality** button switches between them, resuming at the same point.
  - Plain MP4 files that SwiftTorr found itself are downloaded by SwiftTorr with the stream's headers; everything else is saved by yt-dlp.
  - MP4 streams go through a local relay (`/webrelay/…` on 127.0.0.1) that sends the site's headers and cookies and passes seeking through; HLS streams play directly.
  - A page SwiftTorr can't play says so, with **Open in private window**; the ⋯ menu has *Open page in a private window* too. Both open a Brave private window (the default browser when Brave isn't installed).
- **Private mode** (sidebar toggle, purple banner, Settings): nothing about what you search or watch is kept — no recent searches, watch history or resume points, no saved preview frames; the player's title bar and notifications show no titles. *Clear history…* forgets what was kept before. Downloads and bookmarks you choose are still kept.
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
- **Download folder** section at the top of Downloads: everything in the folder right now, whatever put it there, with size and date. **Open in Explorer** opens the folder; each item has **Play** (a video, or a folder's biggest video, in the built-in player), **Show** in File Explorer, and *⋯ → Open*, *Rename…* and *Move to Recycle Bin…*. Items a download is still using can't be renamed or recycled.
- Magnet links, `.torrent` files and URLs; drag and drop, or Ctrl+V anywhere.
- Choose files, sequential download, queue, speed limits, seeding control, resume after restart.
- DHT, PEX, LAN discovery, uTP + TCP, protocol encryption, UPnP / NAT-PMP.
- Tray icon, start with Windows, default app for `magnet:` links and `.torrent` files, keeps the PC awake while downloading.
- Local-only web server (127.0.0.1) protected by a secret token and a Host check.

## Android app
The same engine and features in a touch app for phones and tablets (Android 8.0 or newer). Install `SwiftTorr-1.7.1-android.apk` (64-bit phones, nearly all since 2017) or `SwiftTorr-1.7.1-android-32bit.apk` (old 32-bit phones).

- **Screens** for any size: bottom tabs on phones, a side rail and two columns on tablets and in landscape, light and dark, and the phone's text size.
- **Player**: libVLC with hardware decoding. Tap for controls; double-tap the sides for ±10 s; swipe sideways to seek with preview pictures, up and down for brightness (left) and volume (right); pinch to fill the screen. Audio, subtitles (also from a file), quality, speed, picture size, lock, rotate and a floating window. Resumes where you stopped.
- **Slow connections**: web videos load ahead of the player over several connections, go on by themselves after a break, and on *Auto* start in the size the line carries and step down instead of stopping. A video that runs short goes before other downloads.
- **In the background**: downloads go on with a notification (Pause all, Quit). *Download on Wi-Fi only*, *Run without battery limits* and *Start with the phone* are in Settings.
- **Files** go to `Download/SwiftTorr` by default; any other folder or an SD card needs *All files access*. Android has no recycle bin, so the app keeps its own for 30 days.
- **Private window**: Android browsers don't let other apps open a private tab, so pages open in the app's own private window, which forgets everything when closed.
- Magnet links, `.torrent` files and shared text open in the app.

Build it with `android/build.sh` (see the notes in the file). The Android parts are `*_mobile.go`, `*_android.go`, `web/mobile.*` and `android/`; `go run -tags mobile . -data /tmp/st` runs its engine and screens on a PC, and `go test -tags mobile .` tests them.

## Streaming, honestly
A stream can only play smoothly if the download keeps up with the video's bitrate. A 2 GB 1080p film needs about 2–3 Mbit/s; a 90 GB 4K Blu-ray remux needs about 140 Mbit/s from the swarm. SwiftTorr fetches the next ~3 s at the playhead first and the following ~12 s next, ahead of everything else; on a jump it cancels what peers were still sending for the old position, and when one slow peer holds up the playhead it hands its blocks to faster ones. It keeps a read-ahead of up to ~90 s of video inside the rolling cache, grabs the container index at the end of the file early, opens up to 200 peer connections for a stream, and, when the line is too slow, buffers as much as the cache allows up front instead of stalling again and again. A bigger streaming cache in Settings means fewer pauses on a slow line.

## Build
```
go test ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o SwiftTorr.exe .
```
`third_party/anacrolix-torrent` is anacrolix/torrent v1.66.2 (MPL-2.0) with one added file, `swifttorr-cancel.go` (cancelling stale block requests without dropping peers), used through a `replace` in go.mod. No cgo: libvlc is loaded at run time. Web videos use [yt-dlp](https://github.com/yt-dlp/yt-dlp) (public domain): put `yt-dlp.exe` next to SwiftTorr.exe (the release zip includes it; SwiftTorr keeps it up to date). For the built-in player, put a `vlc` folder next to the exe holding `libvlc.dll`, `libvlccore.dll` and `plugins\` from a 64-bit VLC 3.x install (run `vlc-cache-gen.exe plugins` after trimming plugins); without that folder, SwiftTorr uses an installed VLC if it finds one. Keep `plugins\misc\libgnutls_plugin.dll` when trimming: without it the player can't open any `https://` stream, so web videos served as HLS (XVideos, XNXX, xHamster and others) don't play.

## Notes
- Data lives in `%APPDATA%\SwiftTorr` (state, `.torrent` copies, log).
- Only download and share content you have the right to. Search results come from third-party sites.

## License
SwiftTorr is MIT licensed. The built-in player uses [VLC / libvlc](https://www.videolan.org/vlc/libvlc.html) by VideoLAN, licensed under the LGPL 2.1 or later; its license (`vlc\COPYING.txt`) ships in the release zip and its source is available at https://code.videolan.org/videolan/vlc.
