package app.swifttorr

import android.annotation.SuppressLint
import android.app.Activity
import android.app.AlertDialog
import android.app.PendingIntent
import android.app.PictureInPictureParams
import android.app.RemoteAction
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ActivityInfo
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.graphics.BitmapFactory
import android.graphics.drawable.Icon
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.media.MediaMetadata
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.SystemClock
import android.provider.OpenableColumns
import android.util.Base64
import android.util.Log
import android.util.Rational
import android.view.GestureDetector
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.ScaleGestureDetector
import android.view.View
import android.view.WindowManager
import android.widget.FrameLayout
import android.widget.ImageButton
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.SeekBar
import android.widget.TextView
import androidx.core.content.ContextCompat
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import org.json.JSONObject
import org.videolan.libvlc.LibVLC
import org.videolan.libvlc.Media
import org.videolan.libvlc.MediaPlayer
import org.videolan.libvlc.interfaces.IMedia
import org.videolan.libvlc.util.VLCVideoLayout
import java.io.File
import java.util.concurrent.Executors
import kotlin.math.abs
import kotlin.math.max
import kotlin.math.min

/**
 * The player: libVLC with SwiftTorr's own controls. As on Windows it resumes where a title was
 * left, waits ahead once when the connection is slower than the video (smart buffering), shows
 * preview frames over the seek bar and switches between the qualities of a web video.
 */
class PlayerActivity : Activity() {
    // the video being played, as the engine described it (playMsg in player_mobile.go)
    private var id = 0
    private var url = ""
    private var title = ""
    private var opts = listOf<String>()
    private var quals = listOf<String>()
    private var qualCur = 0
    private var hasHealth = false
    private var local = false
    private var startMs = 0L
    private var autoQ = false // the quality is ours to choose: take a smaller one rather than stop
    private var hls = false
    private var stalls = ArrayDeque<Long>()
    private var stallAt = 0L
    private var seekAt = 0L
    private var waitUntil = 0L
    private var tryOpts: List<String>? = null

    private lateinit var vlc: LibVLC
    private var mp: MediaPlayer? = null
    private var attached = false
    private val bg = Executors.newSingleThreadExecutor() // engine calls about this player, in order
    private val peekBg = Executors.newSingleThreadExecutor()

    private lateinit var video: VLCVideoLayout
    private lateinit var controls: View
    private lateinit var seek: SeekBar
    private lateinit var tPos: TextView
    private lateinit var tLen: TextView
    private lateinit var tStatus: TextView
    private lateinit var tHint: TextView
    private lateinit var bPlay: ImageButton
    private lateinit var spin: View
    private lateinit var peekBox: View
    private lateinit var peekPic: ImageView
    private lateinit var peekTime: TextView
    private lateinit var bQual: TextView
    private lateinit var bSpeed: TextView

    // playback state
    private var state = Opening
    private var buffering = 0f
    private var failed = false
    private var userPaused = false
    private var length = 0L
    private var cur = 0L
    private var pendingSeek = 0L
    private var startedAt = 0L
    private var lastPos = 0L
    private var vw = 0
    private var vh = 0
    private var rate = 1f
    private var scale = MediaPlayer.ScaleType.SURFACE_BEST_FIT
    private var inBack = false // paused because the screen went away
    private var turned = false // the viewer chose the direction
    private var ended = false

    // smart buffering (see smartTick)
    private var smartWait = false
    private var smartOff = 0L
    private var smartDone = 0L
    private var waitEta = 0.0
    private var rateEma = 0.0
    private var bitrate = 0.0
    private var aheadSec = 0.0
    private var healthAt = 0L
    private var healthBusy = false

    // controls
    private var shownUntil = 0L
    private var dragging = false
    private var locked = false
    private var peekHave = -1L
    private var peekBusy = false
    private var peekWant = -1L

    private lateinit var audio: AudioManager
    private var focus: AudioFocusRequest? = null
    private var ducked = false
    private var session: MediaSession? = null
    private var sessionKey = ""
    private var pipReceiver: BroadcastReceiver? = null
    private val noisy = object : BroadcastReceiver() {
        override fun onReceive(c: Context, i: Intent) { if (!userPaused) pauseBy(true) } // headphones pulled out
    }

    // ---- life ----

    override fun onCreate(b: Bundle?) {
        super.onCreate(b)
        val j = intent.getStringExtra("play")?.let { JSONObject(it) }
        if (j == null || Core.ready == null || b != null) { // the app was ended meanwhile: the stream is gone
            finish()
            return
        }
        self?.takeIf { it !== this }?.finish()
        self = this
        if (Core.private || j.optBoolean("private")) window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        if (Build.VERSION.SDK_INT >= 28) window.attributes = window.attributes.apply { layoutInDisplayCutoutMode = WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES }
        WindowCompat.setDecorFitsSystemWindows(window, false)
        setContentView(R.layout.player)
        audio = getSystemService(AudioManager::class.java)
        volumeControlStream = AudioManager.STREAM_MUSIC
        bind()
        val lib = arrayListOf("--no-video-title-show", "--no-stats", "--no-osd", "--http-reconnect", "--network-caching=2000", "--file-caching=1500", "--audio-time-stretch")
        if (applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE != 0) { // test builds: the player's log, and options to try
            lib.add("-vv")
            File(filesDir, "config/vlcopts").takeIf { it.exists() }?.readLines()?.let { tryOpts = it.filter { l -> l.isNotBlank() } }
        } else lib.add("--quiet")
        vlc = LibVLC(this, lib)
        session()
        ContextCompat.registerReceiver(this, noisy, IntentFilter(AudioManager.ACTION_AUDIO_BECOMING_NOISY), ContextCompat.RECEIVER_NOT_EXPORTED)
        open(j)
        window.decorView.post(tick)
    }

    override fun onNewIntent(i: Intent) {
        super.onNewIntent(i)
        i.getStringExtra("play")?.let { report(); drop(); open(JSONObject(it)) }
    }

    private fun open(j: JSONObject) {
        id = j.getInt("id"); url = j.getString("url"); title = j.optString("title")
        opts = j.getJSONArray("opts").let { a -> List(a.length()) { a.getString(it) } }
        quals = j.getJSONArray("quals").let { a -> List(a.length()) { a.getString(it) } }
        qualCur = j.optInt("qualCur"); hasHealth = j.optBoolean("health"); local = j.optBoolean("local"); hls = url.contains(".m3u8", true); autoQ = j.optBoolean("auto"); startMs = j.optLong("startMs")
        findViewById<TextView>(R.id.title).text = title
        bQual.visibility = if (quals.size > 1) View.VISIBLE else View.GONE
        qualName()
        peekHave = -1; peekPic.visibility = View.GONE; peekPic.setImageDrawable(null)
        load(startMs)
    }

    /** (Re)starts the video at a position. */
    private fun load(at: Long) {
        val p = MediaPlayer(vlc)
        mp = p
        state = Opening; buffering = 0f; failed = false; ended = false; userPaused = false; length = 0; cur = at; pendingSeek = at
        openText = ""; startedAt = now(); lastPos = now(); healthAt = 0; rateEma = 0.0; aheadSec = 0.0
        smartWait = false; smartOff = 0; smartDone = 0; waitEta = 0.0; stalls.clear(); stallAt = 0; seekAt = now(); waitUntil = 0
        p.setEventListener { e -> if (mp === p) event(p, e) }
        if (started) attach(p)
        val m = Media(vlc, if (local) Uri.fromFile(File(Uri.parse(url).path ?: "")) else Uri.parse(url))
        m.setHWDecoderEnabled(true, false)
        m.addOption(":network-caching=2000")
        m.addOption(":http-reconnect")
        if (tryOpts != null) tryOpts!!.forEach { m.addOption(it) }
        else if (hls) m.addOption(":adaptive-maxbuffer=120000") // load up to two minutes ahead where the site allows
        if (at > 0) m.addOption(":start-time=" + "%.1f".format(java.util.Locale.ROOT, at / 1000.0))
        opts.forEach { m.addOption(it) }
        p.media = m
        m.release()
        p.videoScale = scale
        if (askFocus()) p.play() else { p.play(); }
        if (rate != 1f) p.rate = rate
        showControls()
        refresh()
    }

    private fun attach(p: MediaPlayer) { if (!attached) { p.attachViews(video, null, true, false); attached = true; p.videoScale = scale } }

    /** Lets go of the running player. Stopping can wait on the network, so it happens aside. */
    private fun drop() {
        val p = mp ?: return
        mp = null
        p.setEventListener(null)
        if (attached) { p.detachViews(); attached = false }
        stopper.execute { try { p.stop() } catch (_: Exception) { }; p.release() }
    }

    private var started = false
    override fun onStart() {
        super.onStart()
        started = true
        val p = mp ?: return
        attach(p)
        if (inBack) {
            inBack = false
            val t = cur
            if (!ended && !failed && t > 0) p.time = t // draws the picture again
            showControls()
        }
    }

    override fun onStop() {
        super.onStop()
        started = false
        val p = mp
        if (p != null) {
            report()
            if (!userPaused && !ended) { userPaused = true; p.pause(); inBack = true } else inBack = true
            if (attached) { p.detachViews(); attached = false }
        }
        if (pip) finish() // the small window was closed
        refresh()
    }

    override fun onDestroy() {
        if (self === this) self = null
        window.decorView.removeCallbacks(tick)
        if (::vlc.isInitialized) {
            report()
            drop()
            val v = vlc
            stopper.execute { v.release() }
            focus?.let { audio.abandonAudioFocusRequest(it) }
            session?.release()
            try { unregisterReceiver(noisy) } catch (_: Exception) { }
            pipReceiver?.let { try { unregisterReceiver(it) } catch (_: Exception) { } }
            val gone = id
            bg.execute { try { Core.call("closed", JSONObject().put("id", gone)) } catch (_: Exception) { } }
        }
        bg.shutdown()
        peekBg.shutdown()
        super.onDestroy()
    }

    // ---- libVLC events ----

    private fun event(p: MediaPlayer, e: MediaPlayer.Event) {
        when (e.type) {
            MediaPlayer.Event.Opening -> state = Opening
            MediaPlayer.Event.Buffering -> { buffering = e.buffering; stall() }
            MediaPlayer.Event.Playing -> { state = Playing; buffering = 100f; stallAt = 0; p.rate = rate }
            MediaPlayer.Event.Paused -> state = Paused
            MediaPlayer.Event.LengthChanged -> length = e.lengthChanged
            MediaPlayer.Event.TimeChanged -> {
                cur = e.timeChanged
                if (pendingSeek > 0) { // :start-time put us there; if the stream ignored it, seek
                    val t = pendingSeek
                    if (cur >= t - 15000) pendingSeek = 0 else if (length > 0) { pendingSeek = 0; seekTo(t) }
                }
            }
            MediaPlayer.Event.Vout -> if (e.voutCount > 0) sizeKnown(p)
            MediaPlayer.Event.EndReached -> { ended = true; state = Ended; report(true); showControls() }
            MediaPlayer.Event.EncounteredError -> { failed = true; showControls() }
            MediaPlayer.Event.Stopped -> state = Stopped
        }
        refresh()
    }

    private fun sizeKnown(p: MediaPlayer) {
        val t = p.currentVideoTrack ?: return
        var w = t.width; var h = t.height
        if (t.orientation >= 4) { val x = w; w = h; h = x } // recorded sideways
        if (t.sarNum > 0 && t.sarDen > 0) w = w * t.sarNum / t.sarDen
        if (w <= 0 || h <= 0) return
        vw = w; vh = h
        // phones: turn the way the video is; tablets stay as they are held
        if (!turned && resources.configuration.smallestScreenWidthDp < 600 && !pip)
            requestedOrientation = if (w >= h) ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE else ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
        pipParams()
    }

    // ---- once or twice a second ----

    private val tick = object : Runnable {
        private fun again() { refresh(); window.decorView.postDelayed(this, 500) }
        override fun run() {
            val p = mp
            if (p != null) {
                if (length <= 0) length = p.length
                smartTick()
                if (stallAt > 0 && now() - stallAt > 6000) { stallAt = 0; if (smaller()) return again() }
                if (now() - lastPos > 5000 && pendingSeek == 0L) report()
            }
            if (controls.visibility == View.VISIBLE && !dragging && now() > shownUntil && !userPaused && !smartWait && state == Playing && !ended && !failed && !touchMode()) hideControls()
            refresh()
            window.decorView.postDelayed(this, 500)
        }
    }

    /** Counts the times a web video ran dry while playing (not after a seek or at the start). */
    private fun stall() {
        if (buffering >= 100f) { stallAt = 0; return }
        if (local || userPaused || stallAt > 0 || state != Playing || now() - seekAt < 9000 || now() - startedAt < 9000) return
        stallAt = now()
        stalls.addLast(now())
        while (stalls.isNotEmpty() && now() - stalls.first() > 90000) stalls.removeFirst()
        if (stalls.size >= 2) smaller()
    }

    private fun heightOf(s: String) = if (s == "4K") 2160 else s.removeSuffix("p").toIntOrNull() ?: 0

    /** Takes the next smaller quality when the choice is ours; false when there is none. */
    private fun smaller(): Boolean {
        if (!autoQ || switching || quals.size < 2) return false
        val cur = heightOf(quals.getOrElse(qualCur) { "" }).let { if (it > 0) it else min(if (vh > 0) min(vh, vw) else 720, 721) }
        val i = quals.indices.filter { heightOf(quals[it]) in 1 until cur }.maxByOrNull { heightOf(quals[it]) } ?: return false
        setQuality(i, true)
        return true
    }

    private fun qualName() { val q = quals.getOrNull(qualCur) ?: "Quality"; bQual.text = if (autoQ && q != "Auto") "Auto ($q)" else q }

    private fun touchMode() = !controls.isInTouchMode && controls.findFocus() != null && now() - shownUntil < 6000

    private fun report(end: Boolean = false) {
        lastPos = now()
        val l = length; val t = if (end) l else cur; val i = id
        if (l > 0 && t > 0) bg.execute { try { Core.call("pos", JSONObject().put("id", i).put("pos", t).put("len", l)) } catch (_: Exception) { } }
    }

    /**
     * Smart buffering, as on Windows: measures how far ahead of the playhead the download is and,
     * when the connection is slower than the video, pauses once until enough is there to reach
     * the end without stalling: (bitrate - speed) x time left.
     */
    private fun smartTick() {
        if (!hasHealth || healthBusy || now() - healthAt < 1000) return
        if (length <= 0) { opening(); return }
        healthAt = now(); healthBusy = true
        val i = id; val len = length; val c = cur
        bg.execute {
            val h = try { Core.call("health", JSONObject().put("id", i).put("frac", c.toDouble() / len).put("len", len)) } catch (_: Exception) { null }
            runOnUiThread { healthBusy = false; if (h != null && i == id && mp != null) smart(h, c, len) }
        }
    }

    /** While a video opens: how much has arrived and how fast, so a slow start isn't a mystery. */
    private fun opening() {
        healthAt = now(); healthBusy = true
        val i = id
        bg.execute {
            val h = try { Core.call("health", JSONObject().put("id", i).put("frac", 0)) } catch (_: Exception) { null }
            runOnUiThread {
                healthBusy = false
                val a = h?.optDouble("ahead") ?: 0.0; val r = h?.optDouble("rate") ?: 0.0
                openText = if (i == id && a > 0) "Opening, %.1f MB loaded".format(a / 1048576) + (if (r > 0) " at %.0f KB/s".format(r / 1024) else "") else ""
            }
        }
    }

    private fun smart(h: JSONObject, cur: Long, len: Long) {
        val p = mp ?: return
        val r = h.optDouble("rate"); val ahead = h.optDouble("ahead"); val flen = h.optDouble("flen"); val cache = h.optDouble("cache")
        if (flen <= 0) return
        bitrate = flen / (len / 1000.0)
        val remain = (len - cur) / 1000.0
        if (h.optBoolean("done")) { // everything to the end is here
            aheadSec = remain
            val was = smartWait
            smartWait = false; waitEta = 0.0
            if ((was || !userPaused) && state == Paused && !inBack) p.play()
            return
        }
        rateEma = if (rateEma == 0.0) r else 0.75 * rateEma + 0.25 * r
        aheadSec = ahead / bitrate
        var need = min((bitrate - rateEma) * remain * 1.1, flen * (1 - cur.toDouble() / len))
        if (cache > 0) need = min(need, cache * 0.6)
        if (smartWait) {
            // at most two minutes at a time, then play what is there
            if (ahead >= need || (rateEma >= bitrate * 1.1 && aheadSec >= 15) || (now() > waitUntil && aheadSec >= 30)) {
                smartWait = false; waitEta = 0.0; smartDone = now()
            } else {
                if (rateEma > 1) waitEta = min((need - ahead) / rateEma, max((waitUntil - now()) / 1000.0, 5.0))
                if (state == Playing) p.pause()
                return
            }
        }
        if (!userPaused && state == Paused) { p.play(); return }
        if (userPaused || now() < smartOff || now() - startedAt < 12000 || state != Playing || cur <= 0) return
        val recent = smartDone > 0 && now() - smartDone < 90000
        if (rateEma < bitrate * 0.97 && ahead < need && ((aheadSec < 4 && !recent) || aheadSec < 1)) {
            if (smaller()) return // a web video on Auto: a smaller picture instead of a wait
            smartWait = true
            waitUntil = now() + 120000
            p.pause()
        }
    }

    // ---- actions ----

    private fun toggle() {
        val p = mp ?: return
        when {
            failed || ended || state == Stopped -> { val t = if (failed) cur else 0; drop(); load(t); return }
            smartWait -> { smartWait = false; userPaused = false; smartOff = now() + 180000; p.play() } // start now anyway
            else -> { userPaused = !userPaused; if (userPaused) p.pause() else { askFocus(); p.play() } }
        }
        refresh()
        showControls()
    }

    private fun pauseBy(on: Boolean) {
        val p = mp ?: return
        if (failed || ended) return
        userPaused = on
        if (on) p.pause() else { smartWait = false; askFocus(); p.play() }
        refresh()
    }

    private fun seekTo(t0: Long) {
        val p = mp ?: return
        if (ended) { drop(); load(t0.coerceAtLeast(0)); return }
        var t = t0
        if (length > 0 && t > length - 1000) t = length - 1000
        t = max(t, 0)
        p.time = t
        seekAt = now(); stallAt = 0
        cur = t; healthAt = 0; aheadSec = 0.0; pendingSeek = 0
        refresh()
    }

    private fun seekBy(d: Long) {
        if (length <= 0) return
        seekTo(cur + d)
        hint((if (d > 0) "+" else "−") + abs(d) / 1000 + " s")
    }

    private var switching = false
    private var openText = ""

    private fun setQuality(i: Int, bySelf: Boolean = false) {
        if (switching) return
        if (!bySelf) autoQ = quals[i] == "Auto"
        if (i == qualCur) { qualName(); return }
        switching = true
        val old = id; val at = cur
        hint(if (bySelf) "Slow connection: switching to ${quals[i]}" else "Switching to ${quals[i]}…")
        bg.execute {
            try {
                val j = Core.call("quality", JSONObject().put("id", old).put("i", i).put("pos", at))
                runOnUiThread {
                    switching = false
                    if (isDestroyed) return@runOnUiThread
                    drop()
                    val frame = peekPic.drawable; val have = peekHave
                    open(j.put("auto", autoQ || bySelf))
                    if (frame != null) { peekPic.setImageDrawable(frame); peekPic.visibility = View.VISIBLE; peekHave = have }
                }
            } catch (e: Exception) { runOnUiThread { switching = false; hint(e.message ?: "This quality can't be played") } }
        }
    }

    // ---- what is shown ----

    private fun clock(ms: Long): String { val s = max(ms, 0) / 1000; return if (s >= 3600) "%d:%02d:%02d".format(s / 3600, s / 60 % 60, s % 60) else "%d:%02d".format(s / 60, s % 60) }
    private fun span(s: Double) = when { s < 60 -> "${s.toInt() + 1} s"; s < 3600 -> "${s.toInt() / 60} min"; else -> "${s.toInt() / 3600} h ${s.toInt() / 60 % 60} min" }

    private fun statusText(): String = when {
        failed -> "This video can't be played. Tap play to try again, or choose another result."
        smartWait && waitEta > 0 -> "Loading ahead, ready in about ${span(waitEta)}. You get %.1f of the %.1f Mbit/s this video needs. Tap play to start now.".format(rateEma * 8 / 1e6, bitrate * 8 / 1e6)
        smartWait -> "Loading ahead so it won't stop…"
        ended -> "Finished"
        state == Opening && startMs > 0 -> "Continuing at ${clock(startMs)}…"
        state == Opening || length <= 0 && state != Playing && state != Paused -> openText.ifEmpty { "Connecting…" }
        buffering < 100 && state != Paused -> "Loading ${buffering.toInt()}%"
        else -> ""
    }

    private fun refresh() {
        if (!::controls.isInitialized) return
        val showPlay = failed || ended || smartWait || userPaused || state == Stopped
        bPlay.setImageResource(if (failed || ended) R.drawable.ic_retry else if (showPlay) R.drawable.ic_play else R.drawable.ic_pause)
        val s = statusText()
        if (tStatus.text.toString() != s) tStatus.text = s
        tStatus.visibility = if (s.isEmpty()) View.GONE else View.VISIBLE
        val busy = !failed && !ended && !userPaused && (state == Opening || buffering < 100 || smartWait)
        spin.visibility = if (busy && !(controls.visibility == View.VISIBLE)) View.VISIBLE else View.GONE
        if (!dragging) {
            tPos.text = clock(cur)
            tLen.text = clock(length)
            seek.progress = if (length > 0) (cur * 10000 / length).toInt() else 0
            seek.secondaryProgress = if (length > 0) min(10000.0, (cur + aheadSec * 1000) * 10000 / length).toInt() else 0
        }
        updateSession()
    }

    private fun bars(show: Boolean) {
        val c = WindowInsetsControllerCompat(window, window.decorView)
        c.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        if (show) c.show(WindowInsetsCompat.Type.systemBars()) else c.hide(WindowInsetsCompat.Type.systemBars())
    }

    private fun showControls() {
        if (pip) return
        if (locked) { unlock.visibility = View.VISIBLE; unlock.removeCallbacks(hideLock); unlock.postDelayed(hideLock, 2500); return }
        shownUntil = now() + 3500
        if (controls.visibility != View.VISIBLE) { controls.visibility = View.VISIBLE; controls.alpha = 0f; controls.animate().alpha(1f).setDuration(120).start() }
        bars(true)
        refresh()
    }

    private fun hideControls() { controls.animate().cancel(); controls.visibility = View.GONE; peekBox.visibility = View.GONE; bars(false); refresh() }

    private lateinit var unlock: TextView
    private val hideLock = Runnable { unlock.visibility = View.GONE }
    private val hideHint = Runnable { tHint.visibility = View.GONE }
    private fun hint(t: String) { tHint.text = t; tHint.visibility = View.VISIBLE; tHint.removeCallbacks(hideHint); tHint.postDelayed(hideHint, 900) }

    // ---- controls ----

    private fun dp(v: Float) = (v * resources.displayMetrics.density)

    @SuppressLint("ClickableViewAccessibility")
    private fun bind() {
        video = findViewById(R.id.video); controls = findViewById(R.id.controls); seek = findViewById(R.id.seek)
        tPos = findViewById(R.id.pos); tLen = findViewById(R.id.len); tStatus = findViewById(R.id.status); tHint = findViewById(R.id.hint)
        bPlay = findViewById(R.id.play); spin = findViewById(R.id.spin); unlock = findViewById(R.id.unlock)
        peekBox = findViewById(R.id.peek); peekPic = findViewById(R.id.peekPic); peekTime = findViewById(R.id.peekTime)
        findViewById<View>(R.id.back).setOnClickListener { finish() }
        bPlay.setOnClickListener { toggle() }
        findViewById<View>(R.id.rew).setOnClickListener { seekBy(-10000); showControls() }
        findViewById<View>(R.id.fwd).setOnClickListener { seekBy(10000); showControls() }
        findViewById<View>(R.id.lock).setOnClickListener { locked = true; hideControls(); showControls() }
        unlock.setOnClickListener { locked = false; unlock.visibility = View.GONE; showControls() }
        findViewById<View>(R.id.rotate).setOnClickListener {
            turned = true
            val land = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
            requestedOrientation = if (land) ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT else ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
            showControls()
        }
        val bPip = findViewById<View>(R.id.pip)
        if (packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)) bPip.setOnClickListener { goPip() } else bPip.visibility = View.GONE
        val menus = findViewById<LinearLayout>(R.id.menus)
        fun pill(t: String, f: () -> Unit) = TextView(this).apply {
            text = t; setTextColor(0xFFFFFFFF.toInt()); setBackgroundResource(R.drawable.pill); gravity = android.view.Gravity.CENTER
            setTextSize(android.util.TypedValue.COMPLEX_UNIT_PX, resources.getDimension(R.dimen.p_text))
            setPadding(dp(16f).toInt(), 0, dp(16f).toInt(), 0); isFocusable = true; isClickable = true; maxLines = 1
            setOnClickListener { f(); showControls() }
            menus.addView(this, LinearLayout.LayoutParams(-2, dp(48f).toInt()).apply { marginStart = dp(4f).toInt(); marginEnd = dp(4f).toInt() })
        }
        pill("Audio") { audioMenu() }
        pill("Subtitles") { subsMenu() }
        bQual = pill("Quality") {
            // Auto is always on offer: the site's adaptive stream, or SwiftTorr choosing among the sizes
            if ("Auto" in quals) choose("Quality", quals, if (autoQ) quals.indexOf("Auto") else qualCur) { setQuality(it) }
            else choose("Quality", listOf("Auto") + quals, if (autoQ) 0 else qualCur + 1) { if (it == 0) { autoQ = true; qualName() } else setQuality(it - 1) }
        }
        bSpeed = pill("Speed") { choose("Speed", SPEEDS.map { speedName(it) }, SPEEDS.indexOf(rate)) { rate = SPEEDS[it]; mp?.rate = rate; bSpeed.text = if (rate == 1f) "Speed" else speedName(rate) } }
        pill("Picture") { choose("Picture size", SCALES.map { it.second }, SCALES.indexOfFirst { it.first == scale }) { setScale(SCALES[it].first) } }

        seek.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(s: SeekBar, v: Int, user: Boolean) {
                if (!user || length <= 0) return
                shownUntil = now() + 3500
                if (!dragging) { seekTo(v * length / 10000); return } // arrow keys
                peekAt(v * length / 10000)
            }
            override fun onStartTrackingTouch(s: SeekBar) { dragging = true }
            override fun onStopTrackingTouch(s: SeekBar) { dragging = false; peekEnd(); if (length > 0) seekTo(s.progress * length / 10000); showControls() }
        })
        ViewCompat.setOnApplyWindowInsetsListener(findViewById(R.id.root)) { _, w ->
            val i = w.getInsetsIgnoringVisibility(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout())
            val side = resources.getDimensionPixelSize(R.dimen.side)
            findViewById<View>(R.id.top).setPadding(i.left + side, i.top + dp(4f).toInt(), i.right + side, dp(18f).toInt())
            findViewById<View>(R.id.bottom).setPadding(i.left + side, dp(20f).toInt(), i.right + side, i.bottom + dp(2f).toInt())
            w
        }
        gestures()
    }

    @SuppressLint("ClickableViewAccessibility")
    private fun gestures() {
        val v = findViewById<View>(R.id.touch)
        var mode = 0 // 1 seek, 2 brightness, 3 volume
        var from = 0f
        var target = 0L
        val g = GestureDetector(this, object : GestureDetector.SimpleOnGestureListener() {
            override fun onDown(e: MotionEvent): Boolean { mode = 0; return true }
            override fun onSingleTapConfirmed(e: MotionEvent): Boolean { if (!locked && controls.visibility == View.VISIBLE) hideControls() else showControls(); return true }
            override fun onDoubleTap(e: MotionEvent): Boolean {
                if (locked) return true
                when { e.x < v.width * 0.35f -> seekBy(-10000); e.x > v.width * 0.65f -> seekBy(10000); else -> toggle() }
                return true
            }
            override fun onScroll(a: MotionEvent?, e: MotionEvent, dx: Float, dy: Float): Boolean {
                if (locked || a == null || e.pointerCount > 1 || mode == -1) return true
                if (a.y < dp(40f) || a.y > v.height - dp(40f)) return true // the system's own edge swipes
                if (mode == 0) {
                    mode = if (abs(e.x - a.x) > abs(e.y - a.y)) 1 else if (a.x < v.width / 2f) 2 else 3
                    from = when (mode) {
                        2 -> window.attributes.screenBrightness.let { if (it >= 0) it else android.provider.Settings.System.getInt(contentResolver, android.provider.Settings.System.SCREEN_BRIGHTNESS, 128) / 255f }
                        3 -> audio.getStreamVolume(AudioManager.STREAM_MUSIC).toFloat() / audio.getStreamMaxVolume(AudioManager.STREAM_MUSIC)
                        else -> 0f
                    }
                    if (mode == 1 && length <= 0) mode = -1
                    if (mode == 1) { dragging = true; showControls() }
                }
                val d = (a.y - e.y) / (v.height * 0.7f)
                when (mode) {
                    1 -> { // the width of the screen is two minutes (or the video, when shorter)
                        target = (cur + ((e.x - a.x) / v.width * min(length, 120000L)).toLong()).coerceIn(0, length)
                        seek.progress = (target * 10000 / length).toInt(); shownUntil = now() + 3500; peekAt(target)
                    }
                    2 -> { val b = (from + d).coerceIn(0.01f, 1f); window.attributes = window.attributes.apply { screenBrightness = b }; hint("Brightness ${(b * 100).toInt()}%") }
                    3 -> { val x = (from + d).coerceIn(0f, 1f); val m = audio.getStreamMaxVolume(AudioManager.STREAM_MUSIC)
                        try { audio.setStreamVolume(AudioManager.STREAM_MUSIC, Math.round(x * m), 0) } catch (_: SecurityException) { }; hint("Volume ${(x * 100).toInt()}%") }
                }
                return true
            }
        })
        g.setIsLongpressEnabled(false) // a slow drag is a drag
        val z = ScaleGestureDetector(this, object : ScaleGestureDetector.SimpleOnScaleGestureListener() {
            override fun onScaleEnd(d: ScaleGestureDetector) {}
            override fun onScaleBegin(d: ScaleGestureDetector): Boolean { acc = 1f; mode = -1; return !locked }
            var acc = 1f
            override fun onScale(d: ScaleGestureDetector): Boolean {
                acc *= d.scaleFactor
                if (acc > 1.15f && scale != MediaPlayer.ScaleType.SURFACE_FIT_SCREEN) setScale(MediaPlayer.ScaleType.SURFACE_FIT_SCREEN)
                else if (acc < 0.87f && scale != MediaPlayer.ScaleType.SURFACE_BEST_FIT) setScale(MediaPlayer.ScaleType.SURFACE_BEST_FIT)
                return true
            }
        })
        v.setOnTouchListener { _, e ->
            z.onTouchEvent(e)
            g.onTouchEvent(e)
            if (e.actionMasked == MotionEvent.ACTION_UP || e.actionMasked == MotionEvent.ACTION_CANCEL) {
                if (mode == 1) { dragging = false; peekEnd(); if (e.actionMasked == MotionEvent.ACTION_UP) seekTo(target); showControls() }
                mode = 0
            }
            true
        }
    }

    private fun setScale(s: MediaPlayer.ScaleType) { scale = s; mp?.videoScale = s; hint(SCALES.first { it.first == s }.second) }

    // ---- preview frames over the seek bar ----

    private fun peekAt(ms: Long) {
        tPos.text = clock(ms)
        peekTime.text = clock(ms)
        peekBox.visibility = View.VISIBLE
        placePeek()
        peekWant = ms
        askPeek()
    }

    private fun placePeek() {
        val rootV = findViewById<View>(R.id.root)
        peekBox.measure(View.MeasureSpec.makeMeasureSpec(rootV.width, View.MeasureSpec.AT_MOST), View.MeasureSpec.makeMeasureSpec(rootV.height, View.MeasureSpec.AT_MOST))
        val loc = IntArray(2); seek.getLocationInWindow(loc)
        val r = IntArray(2); rootV.getLocationInWindow(r)
        val inner = seek.width - seek.paddingLeft - seek.paddingRight
        val x = loc[0] - r[0] + seek.paddingLeft + inner * (seek.progress / 10000f) - peekBox.measuredWidth / 2f
        val lp = peekBox.layoutParams as FrameLayout.LayoutParams
        lp.leftMargin = x.toInt().coerceIn(dp(8f).toInt(), max(dp(8f).toInt(), rootV.width - peekBox.measuredWidth - dp(8f).toInt()))
        lp.topMargin = max(0, loc[1] - r[1] - peekBox.measuredHeight - dp(4f).toInt())
        peekBox.layoutParams = lp
    }

    private fun askPeek() {
        if (peekBusy || !dragging) return
        peekBusy = true
        val i = id; val ms = peekWant; val len = length; val have = peekHave
        peekBg.execute {
            val r = try { Core.call("peek", JSONObject().put("id", i).put("ms", ms).put("len", len).put("have", have)) } catch (_: Exception) { null }
            val pic = r?.optString("jpeg")?.takeIf { it.isNotEmpty() }?.let { val b = Base64.decode(it, Base64.DEFAULT); BitmapFactory.decodeByteArray(b, 0, b.size) }
            runOnUiThread {
                peekBusy = false
                if (i != id || isDestroyed) return@runOnUiThread
                if (pic != null) { peekHave = r!!.optLong("at"); peekPic.setImageBitmap(pic); peekPic.visibility = View.VISIBLE; if (dragging) placePeek() }
                peekPic.alpha = if (r?.optBoolean("exact") == true) 1f else 0.6f
                if (dragging) peekBox.postDelayed({ askPeek() }, 160)
            }
        }
    }

    private fun peekEnd() { peekBox.visibility = View.GONE; val i = id; peekBg.execute { try { Core.call("peekEnd", JSONObject().put("id", i)) } catch (_: Exception) { } } }

    // ---- menus ----

    private fun choose(title: String, items: List<String>, cur: Int, f: (Int) -> Unit) {
        if (items.isEmpty()) return
        AlertDialog.Builder(this).setTitle(title).setSingleChoiceItems(items.toTypedArray(), cur) { d, i -> d.dismiss(); f(i) }.show().also { over(it) }
    }

    /** Keeps the bars hidden under a dialog and the controls up while it is open. */
    private fun over(d: AlertDialog) { if (Core.private) d.window?.addFlags(WindowManager.LayoutParams.FLAG_SECURE); d.setOnDismissListener { showControls() } }

    private fun audioMenu() {
        val p = mp ?: return
        val t = p.audioTracks
        if (t.isNullOrEmpty()) { hint("The sound isn't loaded yet"); return }
        choose("Audio", t.map { if (it.id == -1) "Off" else it.name }, t.indexOfFirst { it.id == p.audioTrack }) { p.setAudioTrack(t[it].id) }
    }

    private fun subsMenu() {
        val p = mp ?: return
        val t = p.spuTracks ?: arrayOf()
        val names = ArrayList<String>()
        if (t.none { it.id == -1 }) names.add("Off")
        val shift = names.size
        t.forEach { names.add(if (it.id == -1) "Off" else it.name) }
        val curI = if (p.spuTrack == -1) names.indexOf("Off") else t.indexOfFirst { it.id == p.spuTrack } + shift
        names.add("Open a subtitle file…")
        choose("Subtitles", names, curI) { i ->
            when {
                i == names.size - 1 -> try {
                    startActivityForResult(Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*"), SUBS)
                } catch (_: Exception) { hint("This phone has no file picker") }
                i < shift -> p.setSpuTrack(-1)
                else -> p.setSpuTrack(t[i - shift].id)
            }
        }
    }

    override fun onActivityResult(q: Int, code: Int, d: Intent?) {
        super.onActivityResult(q, code, d)
        val u = d?.data
        if (q != SUBS || code != RESULT_OK || u == null) return
        bg.execute {
            try {
                var name = "subtitles.srt"
                contentResolver.query(u, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { if (it.moveToFirst()) it.getString(0)?.let { n -> name = n } }
                val ext = name.substringAfterLast('.', "srt").lowercase()
                if (ext !in setOf("srt", "ass", "ssa", "vtt", "sub", "idx", "smi", "txt", "sup", "ttml")) throw IllegalStateException("This isn't a subtitle file")
                val f = File(File(cacheDir, "subs").apply { mkdirs() }, "subtitles-${System.currentTimeMillis()}.$ext")
                contentResolver.openInputStream(u)!!.use { i -> f.outputStream().use { i.copyTo(it) } }
                runOnUiThread { mp?.addSlave(IMedia.Slave.Type.Subtitle, Uri.fromFile(f), true); hint("Subtitles on") }
            } catch (e: Exception) { runOnUiThread { hint(if (e is IllegalStateException) e.message!! else "The subtitle file can't be read") } }
        }
    }

    // ---- sound and the media buttons ----

    private fun askFocus(): Boolean {
        val f = focus ?: AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
            .setAudioAttributes(AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA).setContentType(AudioAttributes.CONTENT_TYPE_MOVIE).build())
            .setOnAudioFocusChangeListener({ c ->
                val p = mp
                when (c) {
                    AudioManager.AUDIOFOCUS_LOSS -> if (!userPaused) pauseBy(true)
                    AudioManager.AUDIOFOCUS_LOSS_TRANSIENT -> if (!userPaused) { pauseBy(true); ducked = true }
                    AudioManager.AUDIOFOCUS_LOSS_TRANSIENT_CAN_DUCK -> p?.volume = 35
                    AudioManager.AUDIOFOCUS_GAIN -> { p?.volume = 100; if (ducked) { ducked = false; if (started) pauseBy(false) } }
                }
            }, Core.main).build().also { focus = it }
        return audio.requestAudioFocus(f) == AudioManager.AUDIOFOCUS_REQUEST_GRANTED
    }

    private fun session() {
        session = MediaSession(this, "SwiftTorr").apply {
            setCallback(object : MediaSession.Callback() {
                override fun onPlay() { if (userPaused || smartWait || ended || failed) toggle() }
                override fun onPause() { if (!userPaused) pauseBy(true) }
                override fun onSeekTo(t: Long) = seekTo(t)
                override fun onFastForward() = seekBy(10000)
                override fun onRewind() = seekBy(-10000)
                override fun onStop() = finish()
            }, Core.main)
        }
    }

    private fun updateSession() {
        val s = session ?: return
        val playing = state == Playing && !userPaused && !smartWait && !ended && !failed
        val key = "$playing|$length|$title|${cur / 5000}|$rate"
        if (key == sessionKey) return
        val meta = sessionKey.split('|').let { it.size < 3 || it[1] != "$length" || it[2] != title }
        sessionKey = key
        if (meta) s.setMetadata(MediaMetadata.Builder().putString(MediaMetadata.METADATA_KEY_TITLE, if (Core.private) "SwiftTorr" else title).putLong(MediaMetadata.METADATA_KEY_DURATION, length).build())
        s.setPlaybackState(PlaybackState.Builder().setActions(PlaybackState.ACTION_PLAY or PlaybackState.ACTION_PAUSE or PlaybackState.ACTION_PLAY_PAUSE or PlaybackState.ACTION_SEEK_TO or PlaybackState.ACTION_FAST_FORWARD or PlaybackState.ACTION_REWIND or PlaybackState.ACTION_STOP)
            .setState(if (playing) PlaybackState.STATE_PLAYING else PlaybackState.STATE_PAUSED, cur, if (playing) rate else 0f).build())
        s.isActive = !ended
        if (pip || Build.VERSION.SDK_INT >= 31) pipParams()
    }

    // ---- the small window ----

    private val pip get() = isInPictureInPictureMode
    private var pipKey = ""

    private fun params(): PictureInPictureParams {
        val playing = !userPaused && !ended && !failed
        val b = PictureInPictureParams.Builder()
        if (vw > 0 && vh > 0) {
            val r = vw.toDouble() / vh
            b.setAspectRatio(if (r > 2.35) Rational(235, 100) else if (r < 0.45) Rational(45, 100) else Rational(vw, vh))
        }
        val act = PendingIntent.getBroadcast(this, 3, Intent(PIP).setPackage(packageName), PendingIntent.FLAG_IMMUTABLE)
        b.setActions(listOf(RemoteAction(Icon.createWithResource(this, if (playing) R.drawable.ic_pause else R.drawable.ic_play), if (playing) "Pause" else "Play", if (playing) "Pause" else "Play", act)))
        if (Build.VERSION.SDK_INT >= 31) b.setAutoEnterEnabled(playing && state == Playing).setSeamlessResizeEnabled(true)
        return b.build()
    }

    private fun pipParams() {
        if (!packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)) return
        val k = "$vw|$vh|$userPaused|$ended|$failed|$state"
        if (k == pipKey) return
        pipKey = k
        try { setPictureInPictureParams(params()) } catch (e: Exception) { Log.w("SwiftTorr", e) }
    }

    private fun goPip() { hideControls(); try { enterPictureInPictureMode(params()) } catch (_: Exception) { hint("The small window is turned off for SwiftTorr in Android's settings") } }

    override fun onUserLeaveHint() {
        super.onUserLeaveHint()
        if (Build.VERSION.SDK_INT < 31 && state == Playing && !userPaused && packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)) goPip()
    }

    override fun onPictureInPictureModeChanged(on: Boolean, c: Configuration) {
        super.onPictureInPictureModeChanged(on, c)
        if (on) {
            controls.visibility = View.GONE; unlock.visibility = View.GONE; tHint.visibility = View.GONE
            if (pipReceiver == null) pipReceiver = object : BroadcastReceiver() { override fun onReceive(x: Context, i: Intent) { if (smartWait || failed || ended) toggle() else pauseBy(!userPaused) } }
                .also { ContextCompat.registerReceiver(this, it, IntentFilter(PIP), ContextCompat.RECEIVER_NOT_EXPORTED) }
        } else {
            pipReceiver?.let { unregisterReceiver(it) }
            pipReceiver = null
            if (!started) finish() else showControls()
        }
        video.post { mp?.updateVideoSurfaces() }
    }

    override fun onConfigurationChanged(c: Configuration) {
        super.onConfigurationChanged(c)
        video.post { mp?.updateVideoSurfaces() }
    }

    override fun onWindowFocusChanged(has: Boolean) { super.onWindowFocusChanged(has); if (has && ::controls.isInitialized && controls.visibility != View.VISIBLE) bars(false) }

    // ---- keyboards and remotes ----

    override fun onKeyDown(k: Int, e: KeyEvent): Boolean {
        if (locked && k != KeyEvent.KEYCODE_BACK && k != KeyEvent.KEYCODE_VOLUME_UP && k != KeyEvent.KEYCODE_VOLUME_DOWN) { showControls(); return true }
        val hidden = controls.visibility != View.VISIBLE
        when (k) {
            KeyEvent.KEYCODE_SPACE, KeyEvent.KEYCODE_K, KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE, KeyEvent.KEYCODE_HEADSETHOOK -> toggle()
            KeyEvent.KEYCODE_MEDIA_PLAY -> if (userPaused) toggle()
            KeyEvent.KEYCODE_MEDIA_PAUSE -> pauseBy(true)
            KeyEvent.KEYCODE_J, KeyEvent.KEYCODE_MEDIA_REWIND -> seekBy(-10000)
            KeyEvent.KEYCODE_L, KeyEvent.KEYCODE_MEDIA_FAST_FORWARD -> seekBy(10000)
            KeyEvent.KEYCODE_DPAD_LEFT -> if (hidden) seekBy(-10000) else { showControls(); return super.onKeyDown(k, e) }
            KeyEvent.KEYCODE_DPAD_RIGHT -> if (hidden) seekBy(10000) else { showControls(); return super.onKeyDown(k, e) }
            KeyEvent.KEYCODE_DPAD_UP, KeyEvent.KEYCODE_DPAD_DOWN, KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER ->
                if (hidden) { showControls(); bPlay.requestFocus() } else { showControls(); return super.onKeyDown(k, e) }
            KeyEvent.KEYCODE_M -> audio.adjustStreamVolume(AudioManager.STREAM_MUSIC, AudioManager.ADJUST_TOGGLE_MUTE, AudioManager.FLAG_SHOW_UI)
            KeyEvent.KEYCODE_ESCAPE -> finish()
            else -> return super.onKeyDown(k, e)
        }
        return true
    }

    @Deprecated("plain back")
    override fun onBackPressed() { if (locked) showControls() else { @Suppress("DEPRECATION") super.onBackPressed() } }

    private fun now() = SystemClock.elapsedRealtime()
    private fun speedName(s: Float) = (if (s == s.toInt().toFloat()) s.toInt().toString() else s.toString()) + "×"

    companion object {
        private const val Opening = 0
        private const val Playing = 1
        private const val Paused = 2
        private const val Stopped = 3
        private const val Ended = 4
        private const val SUBS = 5
        private const val PIP = "app.swifttorr.PIP"
        private val SPEEDS = listOf(0.5f, 0.75f, 1f, 1.25f, 1.5f, 1.75f, 2f)
        private val SCALES = listOf(MediaPlayer.ScaleType.SURFACE_BEST_FIT to "Fit", MediaPlayer.ScaleType.SURFACE_FIT_SCREEN to "Fill (cuts the edges)", MediaPlayer.ScaleType.SURFACE_FILL to "Stretch",
            MediaPlayer.ScaleType.SURFACE_16_9 to "16:9", MediaPlayer.ScaleType.SURFACE_4_3 to "4:3", MediaPlayer.ScaleType.SURFACE_ORIGINAL to "Original size")
        private val stopper = Executors.newSingleThreadExecutor()
        private var self: PlayerActivity? = null

        /** Opens the player; runs on an engine thread. */
        fun play(c: Context, msg: JSONObject) {
            val i = Intent(c, PlayerActivity::class.java).putExtra("play", msg.toString())
            val top = App.top?.get()
            when {
                top is PlayerActivity && !top.isInPictureInPictureMode -> top.startActivity(i) // singleTop: plays there
                top != null -> top.startActivity(i)
                else -> Notes.ready(c, if (Core.private) "Your video" else msg.optString("title"), i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            }
        }
    }
}
