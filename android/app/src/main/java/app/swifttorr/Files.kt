package app.swifttorr

import android.app.Activity
import android.app.DownloadManager
import android.content.ActivityNotFoundException
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.media.MediaScannerConnection
import android.net.Uri
import android.os.Environment
import android.provider.DocumentsContract
import android.webkit.MimeTypeMap
import androidx.core.content.FileProvider
import java.io.File

/** Handing files, folders and links to other apps. */
object Files {
    private val more = mapOf("mkv" to "video/x-matroska", "m4v" to "video/mp4", "ts" to "video/mp2t", "m2ts" to "video/mp2t", "flv" to "video/x-flv",
        "wmv" to "video/x-ms-wmv", "avi" to "video/x-msvideo", "opus" to "audio/ogg", "flac" to "audio/flac", "srt" to "application/x-subrip",
        "nfo" to "text/plain", "epub" to "application/epub+zip", "mobi" to "application/x-mobipocket-ebook", "cbz" to "application/vnd.comicbook+zip",
        "cbr" to "application/vnd.comicbook-rar", "rar" to "application/vnd.rar", "7z" to "application/x-7z-compressed", "torrent" to "application/x-bittorrent")

    fun mime(f: File): String {
        val e = f.extension.lowercase()
        return more[e] ?: MimeTypeMap.getSingleton().getMimeTypeFromExtension(e) ?: "application/octet-stream"
    }

    private fun uri(c: Context, f: File): Uri = FileProvider.getUriForFile(c, "app.swifttorr.files", f)

    /** Starts a screen of another app from ours in front (or on its own). */
    fun launch(c: Context, i: Intent) {
        val a: Activity? = App.top?.get()
        if (a != null) a.startActivity(i) else c.startActivity(i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }

    private fun without(c: Context, i: Intent, title: String): Intent = Intent.createChooser(i, title)
        .putExtra(Intent.EXTRA_EXCLUDE_COMPONENTS, arrayOf(ComponentName(c, MainActivity::class.java)))

    fun open(c: Context, f: File, dir: Boolean, reveal: Boolean) {
        if (dir && !reveal) { folder(c, f); return }
        if (reveal) { folder(c, f.parentFile ?: f); return }
        if (f.extension.equals("apk", true)) throw IllegalStateException("To install an app, open it from your Files app")
        val i = Intent(Intent.ACTION_VIEW).setDataAndType(uri(c, f), mime(f)).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        try { launch(c, i) } catch (_: ActivityNotFoundException) {
            throw IllegalStateException("No app on this phone opens ${if (f.extension.isEmpty()) "this file" else "." + f.extension + " files"}. Share it to another app instead.")
        }
    }

    /** Shows a folder in the phone's Files app. */
    private fun folder(c: Context, d: File) {
        val p = d.absolutePath
        @Suppress("DEPRECATION") val main = Environment.getExternalStorageDirectory().absolutePath
        val id = when {
            p == main || p.startsWith("$main/") -> "primary:" + p.removePrefix(main).trimStart('/')
            p.startsWith("/storage/") -> p.removePrefix("/storage/").let { it.substringBefore('/') + ":" + it.substringAfter('/', "") }
            else -> null
        }
        if (id != null) {
            val u = DocumentsContract.buildDocumentUri("com.android.externalstorage.documents", id)
            val i = Intent(Intent.ACTION_VIEW).setDataAndType(u, DocumentsContract.Document.MIME_TYPE_DIR).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            try { launch(c, i); return } catch (_: Exception) { }
        }
        try { launch(c, Intent(DownloadManager.ACTION_VIEW_DOWNLOADS)) } catch (_: Exception) {
            throw IllegalStateException("This phone has no Files app that opens folders. The folder is $p")
        }
    }

    fun share(c: Context, f: File) {
        val i = Intent(Intent.ACTION_SEND).setType(mime(f)).putExtra(Intent.EXTRA_STREAM, uri(c, f)).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        i.clipData = android.content.ClipData.newRawUri(f.name, uri(c, f))
        launch(c, without(c, i, f.name).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))
    }

    fun shareText(c: Context, t: String) =
        launch(c, without(c, Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, t), "Share"))

    private fun streamIntent(url: String) = Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse(url), "video/*")

    fun canStream(c: Context) = streamIntent("http://127.0.0.1:1/a").resolveActivity(c.packageManager) != null

    fun openStream(c: Context, url: String) = launch(c, without(c, streamIntent(url), "Open in"))

    fun brave(c: Context): String? = listOf("com.brave.browser", "com.brave.browser_beta", "com.brave.browser_nightly").firstOrNull {
        try { c.packageManager.getPackageInfo(it, 0); true } catch (_: Exception) { false }
    }

    fun openPrivate(c: Context, url: String) = launch(c, Intent(c, PrivateActivity::class.java).setData(Uri.parse(url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))

    /** Tells the phone's gallery and music apps about a finished download. */
    fun scan(c: Context, f: File) {
        val l = f.walkTopDown().maxDepth(6).filter { it.isFile }.take(500).map { it.path }.toList()
        if (l.isNotEmpty()) MediaScannerConnection.scanFile(c, l.toTypedArray(), null, null)
    }
}
