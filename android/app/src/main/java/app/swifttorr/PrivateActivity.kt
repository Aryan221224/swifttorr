package app.swifttorr

import android.annotation.SuppressLint
import android.app.Activity
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Intent
import android.content.pm.ActivityInfo
import android.graphics.Bitmap
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PersistableBundle
import android.text.InputType
import android.text.TextUtils
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.WindowInsets
import android.view.WindowInsetsController
import android.view.WindowManager
import android.view.inputmethod.EditorInfo
import android.webkit.CookieManager
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebSettings
import android.webkit.WebStorage
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.ImageButton
import android.widget.LinearLayout
import android.widget.PopupMenu
import android.widget.ProgressBar
import android.widget.Toast
import java.io.File

/**
 * A private window for opening a video's page. Android browsers don't let other apps open a
 * private tab, so the app has its own: a separate process whose cookies, cache and history are
 * wiped when it closes.
 */
class PrivateActivity : Activity() {
    private lateinit var web: WebView
    private lateinit var box: FrameLayout
    private lateinit var page: LinearLayout
    private lateinit var addr: EditText
    private lateinit var bar: ProgressBar
    private var full: View? = null
    private var fullDone: WebChromeClient.CustomViewCallback? = null

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(b: Bundle?) {
        super.onCreate(b)
        if (Build.VERSION.SDK_INT >= 28 && !named) { named = true; wipeFiles(); WebView.setDataDirectorySuffix(SUFFIX) }
        window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        val d = resources.displayMetrics.density
        fun px(v: Int) = (v * d).toInt()
        box = FrameLayout(this)
        page = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        val top = LinearLayout(this).apply { gravity = Gravity.CENTER_VERTICAL; setPadding(px(4), px(4), px(4), px(4)) }
        fun btn(icon: Int, name: String, f: (View) -> Unit) = ImageButton(this).apply {
            setImageResource(icon); contentDescription = name; setBackgroundResource(R.drawable.press); setOnClickListener(f)
            top.addView(this, LinearLayout.LayoutParams(px(46), px(46)))
        }
        btn(R.drawable.ic_close, "Close") { finish() }
        addr = EditText(this).apply {
            setSingleLine(); ellipsize = TextUtils.TruncateAt.END; textSize = 15f; setTextColor(0xFFF1F2F5.toInt()); setBackgroundResource(R.drawable.pill)
            setPadding(px(16), 0, px(16), 0); inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            imeOptions = EditorInfo.IME_ACTION_GO or EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING or EditorInfo.IME_FLAG_NO_EXTRACT_UI
            setSelectAllOnFocus(true)
            setOnEditorActionListener { _, _, _ -> go(text.toString()); true }
            setOnFocusChangeListener { _, has -> setText(if (has) web.url.orEmpty() else host(web.url)); if (has) post { selectAll() } }
        }
        top.addView(addr, LinearLayout.LayoutParams(0, px(48), 1f))
        btn(R.drawable.ic_reload, "Reload") { web.reload() }
        btn(R.drawable.ic_more, "More") { menu(it) }
        bar = ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal).apply { max = 100; progressTintList = android.content.res.ColorStateList.valueOf(0xFFA681FF.toInt()) }
        web = WebView(this)
        page.addView(top)
        page.addView(bar, LinearLayout.LayoutParams(-1, px(3)))
        page.addView(web, LinearLayout.LayoutParams(-1, 0, 1f))
        box.addView(page, FrameLayout.LayoutParams(-1, -1))
        setContentView(box)

        CookieManager.getInstance().setAcceptThirdPartyCookies(web, false)
        web.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            loadWithOverviewMode = true
            useWideViewPort = true
            builtInZoomControls = true
            displayZoomControls = false
            allowFileAccess = false
            allowContentAccess = false
            setSupportMultipleWindows(false) // no pop-up windows
            mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            @Suppress("DEPRECATION") saveFormData = false
            userAgentString = userAgentString.replace("; wv", "").replace(Regex("Version/\\S+ "), "") // sites serve WebViews a broken page
        }
        web.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(v: WebView, q: WebResourceRequest): Boolean = when (q.url.scheme) {
                "https", "about", "blob", "data" -> false
                "http" -> { if (q.isForMainFrame) v.loadUrl("https" + q.url.toString().removePrefix("http")); true }
                else -> true // links that open other apps
            }
            override fun onPageStarted(v: WebView, u: String?, i: Bitmap?) { if (!addr.isFocused) addr.setText(host(u)) }
        }
        web.webChromeClient = object : WebChromeClient() {
            override fun onProgressChanged(v: WebView, p: Int) { bar.progress = p; bar.visibility = if (p >= 100) View.INVISIBLE else View.VISIBLE }
            override fun onShowCustomView(v: View, cb: CustomViewCallback) {
                full = v; fullDone = cb
                box.addView(v, FrameLayout.LayoutParams(-1, -1)); page.visibility = View.GONE
                requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_SENSOR
                bars(false); window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
            }
            override fun onHideCustomView() {
                full?.let { box.removeView(it) }; full = null; fullDone = null
                page.visibility = View.VISIBLE; requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
                bars(true); window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
            }
        }
        web.setDownloadListener { _, _, _, _, _ -> Toast.makeText(this, "Use Download in SwiftTorr to keep a video", Toast.LENGTH_LONG).show() }
        load(intent)
    }

    override fun onNewIntent(i: Intent) { super.onNewIntent(i); load(i) }
    private fun load(i: Intent) { i.dataString?.takeIf { it.startsWith("https://") }?.let { web.loadUrl(it) } }

    private fun go(t0: String) {
        val t = t0.trim()
        if (t.isEmpty()) return
        web.requestFocus()
        getSystemService(android.view.inputmethod.InputMethodManager::class.java).hideSoftInputFromWindow(web.windowToken, 0)
        web.loadUrl(when {
            t.startsWith("https://") -> t
            t.startsWith("http://") -> "https" + t.removePrefix("http")
            t.contains('.') && !t.contains(' ') -> "https://$t"
            else -> "https://search.brave.com/search?q=" + Uri.encode(t)
        })
    }

    private fun host(u: String?) = u?.let { Uri.parse(it).host?.removePrefix("www.") }.orEmpty()

    private fun menu(v: View) {
        val brave = Files.brave(this)
        PopupMenu(this, v).apply {
            menu.add(0, 1, 0, "Go back").isEnabled = web.canGoBack()
            menu.add(0, 2, 0, "Copy link")
            menu.add(0, 3, 0, if (brave != null) "Open in Brave (not private)" else "Open in the browser (not private)")
            menu.add(0, 4, 0, "Close and forget")
            setOnMenuItemClickListener {
                val u = web.url ?: intent.dataString.orEmpty()
                when (it.itemId) {
                    1 -> web.goBack()
                    2 -> {
                        val c = ClipData.newPlainText("link", u)
                        if (Build.VERSION.SDK_INT >= 33) c.description.extras = PersistableBundle().apply { putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true) }
                        getSystemService(ClipboardManager::class.java).setPrimaryClip(c)
                    }
                    3 -> try { startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(u)).setPackage(brave)) } catch (_: Exception) { Toast.makeText(this@PrivateActivity, "No browser found", Toast.LENGTH_SHORT).show() }
                    4 -> finish()
                }
                true
            }
        }.show()
    }

    private fun bars(show: Boolean) {
        if (Build.VERSION.SDK_INT >= 30) window.insetsController?.let {
            it.systemBarsBehavior = WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            if (show) it.show(WindowInsets.Type.systemBars()) else it.hide(WindowInsets.Type.systemBars())
        } else @Suppress("DEPRECATION") {
            window.decorView.systemUiVisibility = if (show) 0 else View.SYSTEM_UI_FLAG_FULLSCREEN or View.SYSTEM_UI_FLAG_HIDE_NAVIGATION or View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY
        }
    }

    @Deprecated("the page first")
    override fun onBackPressed() { if (full != null) fullDone?.onCustomViewHidden() else if (web.canGoBack()) web.goBack() else finish() }

    override fun onPause() { super.onPause(); web.onPause() }
    override fun onResume() { super.onResume(); web.onResume() }

    override fun onDestroy() {
        web.stopLoading()
        CookieManager.getInstance().removeAllCookies(null)
        web.clearCache(true); web.clearHistory(); web.clearFormData()
        if (Build.VERSION.SDK_INT >= 28) WebStorage.getInstance().deleteAllData() // its own data folder: the app's page is not touched
        (web.parent as? ViewGroup)?.removeView(web)
        web.destroy()
        super.onDestroy()
        if (isFinishing && Build.VERSION.SDK_INT >= 28) window.decorView.postDelayed({ wipeFiles(); android.os.Process.killProcess(android.os.Process.myPid()) }, 400)
    }

    /** What a web page left behind goes with the window (and at the next opening, if the phone ended us first). */
    private fun wipeFiles() {
        for (d in listOf(File(applicationInfo.dataDir), cacheDir)) d.listFiles()?.filter { it.name.contains("webview", true) && it.name.endsWith("_$SUFFIX") }?.forEach { it.deleteRecursively() }
    }

    companion object {
        private const val SUFFIX = "private"
        private var named = false
    }
}
