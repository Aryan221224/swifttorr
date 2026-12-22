package app.swifttorr

import android.annotation.SuppressLint
import android.app.Activity
import android.content.Context
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.os.Build
import android.os.Environment
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.os.StatFs
import android.os.storage.StorageManager
import android.util.Log
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.util.concurrent.Executors

/**
 * The Go engine (libswifttorr.so, the same code as SwiftTorr on Windows) and the bridge to it.
 * Both directions pass a method name and JSON.
 */
@SuppressLint("StaticFieldLeak") // the application context
object Core {
    private lateinit var ctx: Context
    val main = Handler(Looper.getMainLooper())
    private val pool = Executors.newCachedThreadPool { r -> Thread(r, "core").apply { isDaemon = true } }

    class Ready(val port: Int, val token: String) {
        val url get() = "http://127.0.0.1:$port/"
    }

    @Volatile var ready: Ready? = null
        private set
    @Volatile var private = false
        private set
    @Volatile var stopping = false
        private set
    @Volatile var status = JSONObject()
        private set
    @Volatile private var metered = false
    @Volatile private var vpn = false
    private var lib = false

    fun init(c: Context) { ctx = c.applicationContext }

    @JvmStatic private external fun nativeCall(method: String, arg: ByteArray): ByteArray?

    /** Calls the engine; throws with its message on failure. Not for the main thread when it may wait. */
    fun call(method: String, arg: JSONObject = JSONObject()): JSONObject {
        if (!lib) throw IllegalStateException("not started")
        val r = nativeCall(method, arg.toString().toByteArray()) ?: return JSONObject()
        val o = JSONObject(String(r))
        if (o.has("error") && !o.isNull("error")) throw IllegalStateException(o.getString("error"))
        return o
    }

    fun async(method: String, arg: JSONObject = JSONObject()) {
        if (lib) pool.execute { try { call(method, arg) } catch (_: Exception) { } }
    }

    fun work(f: () -> Unit) { pool.execute { try { f() } catch (e: Exception) { Log.w("SwiftTorr", e) } } }

    /** Starts the engine once; done runs on the main thread with the address, or an error. */
    fun start(done: (Ready?, String?) -> Unit = { _, _ -> }) {
        ready?.let { done(it, null); return }
        pool.execute {
            var err: String? = null
            try { startNow() } catch (e: Throwable) {
                Log.e("SwiftTorr", "start", e)
                err = e.message ?: e.toString()
            }
            main.post { done(ready, err) }
        }
    }

    @Synchronized private fun startNow() {
        if (ready != null || stopping) return
        if (!lib) { System.loadLibrary("swifttorr"); lib = true }
        val yt = File(ctx.noBackupFilesDir, "yt-dlp.bin")
        ctx.assets.open("yt-dlp.bin").use { i ->
            if (!yt.exists() || yt.length() != i.available().toLong()) {
                val t = File(yt.path + ".tmp")
                t.outputStream().use { i.copyTo(it) }
                t.renameTo(yt)
            }
        }
        val o = JSONObject()
            .put("configDir", File(ctx.filesDir, "config").path)
            .put("downloadDir", defaultDir().path)
            .put("streamDir", File(ctx.noBackupFilesDir, "stream").path)
            .put("tmpDir", File(ctx.cacheDir, "tmp").path)
            .put("nativeDir", ctx.applicationInfo.nativeLibraryDir)
            .put("runtimeDir", File(ctx.noBackupFilesDir, "runtime").path)
            .put("ytdlp", yt.path)
            .put("version", versionName())
        watchNetwork()
        val r = call("start", o)
        ready = Ready(r.getInt("port"), r.getString("token"))
        call("net", net(false))
        setStatus(call("status"))
    }

    fun versionName(): String = ctx.packageManager.getPackageInfo(ctx.packageName, 0).versionName ?: ""

    /** Download/SwiftTorr on the phone, or the app's own folder where storage isn't allowed. */
    private fun defaultDir(): File {
        @Suppress("DEPRECATION")
        val pub = File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "SwiftTorr")
        if (Build.VERSION.SDK_INT >= 30 || storageAllowed()) {
            pub.mkdirs()
            if (pub.isDirectory) return pub
        }
        return File(ctx.getExternalFilesDir(null) ?: ctx.filesDir, "Download").apply { mkdirs() }
    }

    fun storageAllowed() = Build.VERSION.SDK_INT >= 30 ||
        ctx.checkSelfPermission(android.Manifest.permission.WRITE_EXTERNAL_STORAGE) == PackageManager.PERMISSION_GRANTED

    /** Stops everything and ends the process. */
    fun quit() {
        if (stopping) return
        stopping = true
        main.post {
            App.open.forEach { it.get()?.finishAndRemoveTask() }
            CoreService.stop(ctx)
            Thread {
                try { if (lib) call("stop") } catch (_: Exception) { }
                Thread.sleep(300)
                android.os.Process.killProcess(android.os.Process.myPid())
            }.start()
        }
    }

    // ---- the network ----

    private fun net(new: Boolean) = JSONObject().put("metered", metered).put("vpn", vpn).put("new", new)

    private var watching = false
    private fun watchNetwork() {
        if (watching) return
        watching = true
        val cm = ctx.getSystemService(ConnectivityManager::class.java)
        metered = cm.isActiveNetworkMetered && cm.activeNetwork != null
        cm.registerDefaultNetworkCallback(object : ConnectivityManager.NetworkCallback() {
            private var last: Network? = null
            override fun onCapabilitiesChanged(n: Network, c: NetworkCapabilities) {
                val m = !c.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
                val v = c.hasTransport(NetworkCapabilities.TRANSPORT_VPN)
                val new = n != last
                if (m != metered || v != vpn || new) {
                    last = n
                    metered = m
                    vpn = v
                    if (ready != null) async("net", net(new))
                }
            }
        })
    }

    // ---- calls from the engine ----

    /** Runs on an engine thread. */
    @JvmStatic fun onNative(method: String, arg: ByteArray): ByteArray? {
        val r = try {
            handle(method, if (arg.isEmpty()) JSONObject() else JSONObject(String(arg).let { if (it == "null") "{}" else it }))
        } catch (e: Throwable) {
            Log.w("SwiftTorr", "bridge $method", e)
            JSONObject().put("error", e.message ?: e.javaClass.simpleName)
        }
        return r?.toString()?.toByteArray()
    }

    private fun handle(method: String, a: JSONObject): JSONObject? {
        when (method) {
            "info" -> return info()
            "status" -> main.post { setStatus(a) }
            "notify" -> Notes.done(ctx, a.optString("title"), a.optString("body"), a.optString("kind"))
            "scan" -> Files.scan(ctx, File(a.getString("path")))
            "open" -> Files.open(ctx, File(a.getString("path")), a.optBoolean("dir"), a.optBoolean("reveal"))
            "share" -> Files.share(ctx, File(a.getString("path")))
            "private" -> Files.openPrivate(ctx, a.getString("url"))
            "vlc" -> Files.openStream(ctx, a.getString("url"))
            "play" -> PlayerActivity.play(ctx, a)
            "show" -> main.post { MainActivity.show(ctx) }
            "quit" -> main.postDelayed({ quit() }, 300)
            "do" -> return Phone.handle(ctx, a.getString("what"), a)
            else -> throw IllegalArgumentException("unknown call $method")
        }
        return null
    }

    private fun setStatus(s: JSONObject) {
        status = s
        val p = s.optBoolean("private")
        if (p != private) {
            private = p
            main.post { App.open.forEach { w -> w.get()?.let { secure(it); (it as? MainActivity)?.privateChanged(p) } } }
        }
        main.post { CoreService.update(ctx, s) }
    }

    /** Private mode: no picture in the recent apps, no screenshots. */
    fun secure(a: Activity) {
        val f = android.view.WindowManager.LayoutParams.FLAG_SECURE
        if (private) a.window.addFlags(f) else a.window.clearFlags(f)
    }

    private fun info() = JSONObject()
        .put("autostart", App.prefs(ctx).getBoolean("autostart", false))
        .put("notifications", Notes.allowed(ctx))
        .put("allFiles", Build.VERSION.SDK_INT < 30 || Environment.isExternalStorageManager())
        .put("battery", ctx.getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(ctx.packageName))
        .put("vlc", Files.canStream(ctx))
        .put("brave", Files.brave(ctx) != null)
        .put("sdk", Build.VERSION.SDK_INT)
        .put("device", "${Build.MANUFACTURER} ${Build.MODEL}, Android ${Build.VERSION.RELEASE}")
        .put("storages", storages())

    private fun storages(): JSONArray {
        val out = JSONArray()
        val sm = ctx.getSystemService(StorageManager::class.java)
        for (d in ctx.getExternalFilesDirs(null)) {
            val p = d?.path ?: continue
            val root = p.substringBefore("/Android/data/")
            if (root == p) continue
            val v = sm.getStorageVolume(d)
            val name = if (v == null || v.isPrimary) "Internal storage" else v.getDescription(ctx)
            try { StatFs(root) } catch (_: Exception) { continue }
            out.put(JSONObject().put("name", name).put("path", root))
        }
        return out
    }
}
