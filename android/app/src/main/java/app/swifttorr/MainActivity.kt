package app.swifttorr

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Color
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.OpenableColumns
import android.provider.Settings
import android.util.Base64
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.ViewGroup
import android.webkit.RenderProcessGoneDetail
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import org.json.JSONObject

/** The app's screen: SwiftTorr's own page (web/mobile.html, served by the engine) in a WebView. */
class MainActivity : Activity() {
    private lateinit var root: FrameLayout
    private var web: WebView? = null
    private var pageUp = false
    private val waiting = ArrayDeque<JSONObject>()
    private var picker: ValueCallback<Array<Uri>>? = null

    override fun onCreate(b: Bundle?) {
        super.onCreate(b)
        self = this
        Core.secure(this)
        root = FrameLayout(this)
        setContentView(root)
        if (b == null) take(intent)
        if (Build.VERSION.SDK_INT < 30 && !Core.storageAllowed()) {
            requestPermissions(arrayOf(Manifest.permission.WRITE_EXTERNAL_STORAGE, Manifest.permission.READ_EXTERNAL_STORAGE), ASK_STORAGE)
        } else begin()
    }

    private fun begin() {
        Core.start { r, err ->
            if (isDestroyed) return@start
            if (r == null) problem("SwiftTorr couldn't start", err ?: "Unknown error", "Try again") { begin() } else openPage(r)
        }
    }

    @SuppressLint("SetJavaScriptEnabled")
    private fun openPage(r: Core.Ready) {
        root.removeAllViews()
        pageUp = false
        val w = try { WebView(this) } catch (e: Exception) {
            problem("Android System WebView is missing", "SwiftTorr shows its screens with it. Install or turn it on in the Play Store.", "Open") { store() }
            return
        }
        val major = Regex("Chrome/(\\d+)").find(w.settings.userAgentString)?.groupValues?.get(1)?.toIntOrNull() ?: 999
        if (major < 80) {
            w.destroy()
            problem("Android System WebView is too old", "This phone has version $major. Update Android System WebView in the Play Store, then open SwiftTorr again.", "Update") { store() }
            return
        }
        web = w
        w.setBackgroundColor(Color.TRANSPARENT)
        w.overScrollMode = WebView.OVER_SCROLL_NEVER
        w.isVerticalScrollBarEnabled = false
        w.isHorizontalScrollBarEnabled = false
        w.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            allowFileAccess = false
            allowContentAccess = false
            setSupportZoom(false)
            textZoom = minOf(textZoom, 160) // the phone's text size, up to where the layout holds
            cacheMode = if (Core.private) WebSettings.LOAD_NO_CACHE else WebSettings.LOAD_DEFAULT
        }
        w.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(v: WebView, q: WebResourceRequest) = !q.url.toString().startsWith(r.url)
            override fun onRenderProcessGone(v: WebView, d: RenderProcessGoneDetail): Boolean {
                // the page's process was ended (memory) or crashed: show it again
                root.removeView(v)
                v.destroy()
                if (web === v) { web = null; if (!isFinishing) openPage(r) }
                return true
            }
        }
        w.webChromeClient = object : WebChromeClient() {
            override fun onShowFileChooser(v: WebView, cb: ValueCallback<Array<Uri>>, p: FileChooserParams): Boolean {
                picker?.onReceiveValue(null)
                picker = cb
                val i = Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*").putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true)
                return try { startActivityForResult(i, PICK); true } catch (_: Exception) { picker = null; false }
            }
        }
        root.addView(w, FrameLayout.LayoutParams(-1, -1))
        w.resumeTimers()
        w.requestFocus()
        w.loadUrl(r.url + "#t=" + r.token)
    }

    private fun store() {
        val id = "com.google.android.webview"
        for (u in listOf("market://details?id=$id", "https://play.google.com/store/apps/details?id=$id"))
            try { startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(u))); return } catch (_: Exception) { }
        startActivity(Intent(Settings.ACTION_SETTINGS))
    }

    private fun problem(title: String, text: String, yes: String, f: () -> Unit) {
        root.removeAllViews()
        val d = resources.displayMetrics.density
        val box = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            setPadding((32 * d).toInt(), 0, (32 * d).toInt(), 0)
        }
        box.addView(TextView(this).apply { this.text = title; textSize = 20f; gravity = Gravity.CENTER; setTextColor(getColor(R.color.text)) })
        box.addView(TextView(this).apply { this.text = text; textSize = 15f; gravity = Gravity.CENTER; setTextColor(getColor(R.color.mute)); setPadding(0, (10 * d).toInt(), 0, (18 * d).toInt()) })
        box.addView(Button(this).apply { this.text = yes; isAllCaps = false; setOnClickListener { f() } }, LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT))
        root.addView(box, FrameLayout.LayoutParams(-1, -1))
    }

    // ---- what the page asks for (Phone.kt) ----

    fun pageReady() { pageUp = true; while (waiting.isNotEmpty()) send(waiting.removeFirst()) }
    fun haptic() { web?.performHapticFeedback(HapticFeedbackConstants.LONG_PRESS) }
    fun clearWeb() { web?.clearCache(true) }
    fun privateChanged(on: Boolean) {
        web?.settings?.cacheMode = if (on) WebSettings.LOAD_NO_CACHE else WebSettings.LOAD_DEFAULT
        clearWeb()
    }

    fun askNotifications() {
        val p = App.prefs(this)
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED &&
            (!p.getBoolean("askedNotes", false) || shouldShowRequestPermissionRationale(Manifest.permission.POST_NOTIFICATIONS))) {
            p.edit().putBoolean("askedNotes", true).apply()
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), ASK_NOTES)
        } else startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, packageName))
    }

    // ---- links and files from other apps ----

    override fun onNewIntent(i: Intent) { super.onNewIntent(i); setIntent(i); take(i) }

    private fun take(i: Intent?) {
        i ?: return
        i.getStringExtra("tab")?.let { incoming(JSONObject().put("tab", it)); i.removeExtra("tab"); return }
        if (i.flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY != 0) return // reopened from recent apps, not a new link
        when (i.action) {
            Intent.ACTION_VIEW -> i.data?.let { u ->
                when (u.scheme) {
                    "magnet" -> incoming(JSONObject().put("uri", u.toString()))
                    "content", "file" -> file(u)
                }
            }
            Intent.ACTION_SEND -> {
                @Suppress("DEPRECATION") val u = i.getParcelableExtra<Uri>(Intent.EXTRA_STREAM)
                val t = i.getStringExtra(Intent.EXTRA_TEXT)?.trim().orEmpty()
                val link = Regex("""magnet:\?\S+|https?://\S+\.torrent(\?\S*)?""", RegexOption.IGNORE_CASE).find(t)?.value
                when {
                    u != null -> file(u)
                    link != null -> incoming(JSONObject().put("uri", link))
                    t.isNotEmpty() && !t.startsWith("http") -> incoming(JSONObject().put("search", t.lines().first().take(120)))
                    t.isNotEmpty() -> toast("SwiftTorr opens magnet links and .torrent files")
                }
            }
        }
    }

    private fun file(u: Uri) = Core.work {
        try {
            var name = u.lastPathSegment?.substringAfterLast('/') ?: "file.torrent"
            if (u.scheme == "content") contentResolver.query(u, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { if (it.moveToFirst()) it.getString(0)?.let { n -> name = n } }
            val out = java.io.ByteArrayOutputStream()
            contentResolver.openInputStream(u)!!.use { s ->
                val buf = ByteArray(65536)
                while (true) { val n = s.read(buf); if (n < 0) break; out.write(buf, 0, n); if (out.size() > 16 shl 20) throw IllegalStateException("too big") }
            }
            val b = out.toByteArray()
            if (b.isEmpty() || b[0] != 'd'.code.toByte()) throw IllegalStateException("not a torrent")
            Core.main.post { incoming(JSONObject().put("name", name.removeSuffix(".torrent")).put("b64", Base64.encodeToString(b, Base64.NO_WRAP))) }
        } catch (e: Exception) {
            Core.main.post { toast(if (e is IllegalStateException) "This isn't a .torrent file" else "This file can't be read") }
        }
    }

    private fun incoming(o: JSONObject) { if (pageUp) send(o) else waiting.addLast(o) }
    private fun send(o: JSONObject) { web?.evaluateJavascript("window.incoming($o)".replace("\u2028", "").replace("\u2029", ""), null) }
    private fun toast(t: String) = android.widget.Toast.makeText(this, t, android.widget.Toast.LENGTH_LONG).show()

    // ---- the system ----

    override fun onActivityResult(q: Int, code: Int, d: Intent?) {
        super.onActivityResult(q, code, d)
        if (q != PICK) return
        val l = ArrayList<Uri>()
        if (code == RESULT_OK) {
            d?.clipData?.let { for (k in 0 until it.itemCount) l.add(it.getItemAt(k).uri) }
            if (l.isEmpty()) d?.data?.let { l.add(it) }
        }
        picker?.onReceiveValue(if (l.isEmpty()) null else l.toTypedArray())
        picker = null
    }

    override fun onRequestPermissionsResult(q: Int, p: Array<out String>, g: IntArray) {
        super.onRequestPermissionsResult(q, p, g)
        if (q == ASK_STORAGE) begin() else resumePage()
    }

    private fun resumePage() { if (pageUp) web?.evaluateJavascript("window.onResumeApp&&onResumeApp()", null) }

    override fun onResume() { super.onResume(); web?.onResume(); resumePage() }
    override fun onPause() { super.onPause(); web?.onPause() }

    // nothing of the page runs while it can't be seen
    override fun onStart() { super.onStart(); web?.resumeTimers() }
    override fun onStop() { super.onStop(); web?.pauseTimers() }

    @Deprecated("the page decides")
    override fun onBackPressed() {
        val w = web
        if (w == null || !pageUp) { moveTaskToBack(true); return }
        w.evaluateJavascript("window.onBack?onBack():false") { if (it != "true") moveTaskToBack(true) }
    }

    override fun onDestroy() {
        if (self === this) self = null
        web?.let { if (Core.private) it.clearCache(true); root.removeView(it); it.destroy() }
        web = null
        super.onDestroy()
    }

    companion object {
        private const val PICK = 1
        private const val ASK_STORAGE = 2
        private const val ASK_NOTES = 3
        var self: MainActivity? = null
        fun show(c: Context) = c.startActivity(Intent(c, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }
}
