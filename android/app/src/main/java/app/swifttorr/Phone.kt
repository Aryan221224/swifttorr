package app.swifttorr

import android.annotation.SuppressLint
import android.app.Activity
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.PersistableBundle
import android.os.PowerManager
import android.provider.Settings
import org.json.JSONObject
import java.io.File
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit

/** What the settings and menus ask of the phone. Runs on an engine thread. */
object Phone {
    fun handle(c: Context, what: String, a: JSONObject): JSONObject? {
        when (what) {
            "ready" -> Core.main.post { MainActivity.self?.pageReady() }
            "copy" -> ui {
                val clip = ClipData.newPlainText("SwiftTorr", a.getString("text"))
                if (Core.private && Build.VERSION.SDK_INT >= 33) clip.description.extras = PersistableBundle().apply { putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true) }
                c.getSystemService(ClipboardManager::class.java).setPrimaryClip(clip)
            }
            "paste" -> {
                val t = ui { c.getSystemService(ClipboardManager::class.java).primaryClip?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.coerceToText(c)?.toString() ?: "" }
                return JSONObject().put("text", t)
            }
            "shareText" -> Files.shareText(c, a.getString("text"))
            "haptic" -> Core.main.post { MainActivity.self?.haptic() }
            "clearWeb" -> Core.main.post { MainActivity.self?.clearWeb() }
            "autostart" -> {
                val on = a.optBoolean("on")
                App.prefs(c).edit().putBoolean("autostart", on).apply()
                c.packageManager.setComponentEnabledSetting(ComponentName(c, BootReceiver::class.java),
                    if (on) PackageManager.COMPONENT_ENABLED_STATE_ENABLED else PackageManager.COMPONENT_ENABLED_STATE_DISABLED, PackageManager.DONT_KILL_APP)
            }
            "notifications" -> Core.main.post {
                val m = MainActivity.self
                if (m != null && !Notes.allowed(c)) m.askNotifications() else settings(c, Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, c.packageName))
            }
            "battery" -> battery(c)
            "allFiles" -> if (Build.VERSION.SDK_INT >= 30) {
                if (!settings(c, Intent(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION, pkg(c)))) settings(c, Intent(Settings.ACTION_MANAGE_ALL_FILES_ACCESS_PERMISSION))
            }
            "linkSettings" -> if (Build.VERSION.SDK_INT < 31 || !settings(c, Intent(Settings.ACTION_APP_OPEN_BY_DEFAULT_SETTINGS, pkg(c)))) details(c)
            "vpn" -> if (!settings(c, Intent(Settings.ACTION_VPN_SETTINGS))) settings(c, Intent(Settings.ACTION_WIRELESS_SETTINGS))
            "shareLog" -> {
                val out = File(c.cacheDir, "share").apply { mkdirs() }.let { File(it, "swifttorr-log.txt") }
                val dir = File(c.filesDir, "config")
                out.bufferedWriter().use { w ->
                    w.write("SwiftTorr ${Core.versionName()}, ${Build.MANUFACTURER} ${Build.MODEL}, Android ${Build.VERSION.RELEASE}\n\n")
                    for (n in listOf("swifttorr.log.old", "swifttorr.log")) File(dir, n).takeIf { it.exists() }?.let { f ->
                        // stream links carry the app's key: leave it out
                        f.forEachLine { l -> w.write(l.replace(Regex("([?&]t=)[0-9a-f]+"), "$1…") + "\n") }
                    }
                }
                Files.share(c, out)
            }
            "quit" -> Core.main.postDelayed({ Core.quit() }, 300)
            else -> throw IllegalArgumentException("unknown request $what")
        }
        return null
    }

    private fun pkg(c: Context) = Uri.fromParts("package", c.packageName, null)
    private fun details(c: Context) = settings(c, Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, pkg(c)))
    private fun settings(c: Context, i: Intent): Boolean = try { Files.launch(c, i); true } catch (_: Exception) { false }

    @SuppressLint("BatteryLife") // a download manager: the case this request is for
    private fun battery(c: Context) {
        if (c.getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(c.packageName) ||
            !settings(c, Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, pkg(c)))) {
            if (!settings(c, Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS))) details(c)
        }
    }

    private fun <T> ui(f: () -> T): T {
        val t = FutureTask(f)
        Core.main.post(t)
        return t.get(5, TimeUnit.SECONDS)
    }

    fun front(): Activity? = App.top?.get()
}
