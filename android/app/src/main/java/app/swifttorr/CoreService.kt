package app.swifttorr

import android.app.AlarmManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.os.SystemClock
import android.util.Log
import org.json.JSONObject

/**
 * Keeps the app alive while it has something to do (downloading, sharing, streaming, looking for
 * a title), with a notification; ends by itself a little after there is nothing left.
 */
class CoreService : Service() {
    private var wake: PowerManager.WakeLock? = null
    private var wifi: WifiManager.WifiLock? = null
    private var multi: WifiManager.MulticastLock? = null

    override fun onBind(i: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        self = this
        wake = getSystemService(PowerManager::class.java).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "SwiftTorr:run").apply { setReferenceCounted(false) }
        val w = applicationContext.getSystemService(WifiManager::class.java)
        @Suppress("DEPRECATION")
        wifi = w.createWifiLock(if (Build.VERSION.SDK_INT >= 29) WifiManager.WIFI_MODE_FULL_LOW_LATENCY else WifiManager.WIFI_MODE_FULL_HIGH_PERF, "SwiftTorr:wifi").apply { setReferenceCounted(false) }
        multi = w.createMulticastLock("SwiftTorr:lan").apply { setReferenceCounted(false) }
    }

    override fun onStartCommand(i: Intent?, flags: Int, id: Int): Int {
        val n = Notes.running(this, Core.status)
        try {
            if (Build.VERSION.SDK_INT >= 29) startForeground(Notes.RUN, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
            else startForeground(Notes.RUN, n)
        } catch (e: Exception) { // Android refused: started from the background
            Log.w("SwiftTorr", e)
            stopSelf()
            return START_NOT_STICKY
        }
        when (i?.action) {
            PAUSE -> Core.async("pauseAll", JSONObject().put("on", true))
            RESUME -> Core.async("pauseAll", JSONObject().put("on", false))
            QUIT -> { Core.quit(); return START_NOT_STICKY }
        }
        // null: Android ended the app for memory and brings the service back
        Core.start { r, _ -> if (r == null) stopSelf() else apply(Core.status) }
        return START_STICKY
    }

    fun apply(s: JSONObject) {
        val busy = s.optInt("downloading") + s.optInt("streaming") + s.optInt("seeding")
        if (busy > 0) { if (wake?.isHeld == false) wake?.acquire(12 * 3600_000L) } else if (wake?.isHeld == true) wake?.release()
        if (s.optInt("downloading") + s.optInt("streaming") > 0) {
            if (wifi?.isHeld == false) wifi?.acquire()
            if (multi?.isHeld == false) multi?.acquire()
        } else {
            if (wifi?.isHeld == true) wifi?.release()
            if (multi?.isHeld == true) multi?.release()
        }
        TickReceiver.set(this, s.optInt("watches") > 0 || s.optInt("waiting") > 0)
    }

    override fun onDestroy() {
        self = null
        listOf(wake).forEach { if (it?.isHeld == true) it.release() }
        if (wifi?.isHeld == true) wifi?.release()
        if (multi?.isHeld == true) multi?.release()
        super.onDestroy()
    }

    companion object {
        const val PAUSE = "pause"
        const val RESUME = "resume"
        const val QUIT = "quit"
        private var self: CoreService? = null
        private var last = ""
        private var asked = 0L

        private fun work(s: JSONObject) = s.optInt("downloading") + s.optInt("seeding") + s.optInt("streaming") + s.optInt("waiting") + s.optInt("watches")

        /** On the main thread, with every change of the engine's status. */
        fun update(c: Context, s: JSONObject) {
            if (Core.stopping) return
            if (work(s) > 0) {
                idle?.let { Core.main.removeCallbacks(it) }
                idle = null
                val me = self
                if (me == null) {
                    val now = SystemClock.elapsedRealtime()
                    if (now - asked < 5000) return
                    asked = now
                    try { c.startForegroundService(Intent(c, CoreService::class.java)) } catch (e: Exception) { Log.w("SwiftTorr", e) }
                } else {
                    me.apply(s)
                    // the text only changes with what it shows: don't redraw for every byte
                    val k = "${s.optInt("progress")}|${(s.optDouble("down", 0.0) / 52429).toLong()}|${(s.optDouble("up", 0.0) / 52429).toLong()}|${s.optString("name")}|" +
                        listOf("downloading", "seeding", "streaming", "waiting", "watches", "paused").joinToString { s.optInt(it).toString() }
                    if (k != last) { last = k; Notes.post(c, s) }
                }
            } else if (self != null) {
                self?.apply(s)
                if (idle == null) {
                    Notes.post(c, s)
                    idle = Runnable { idle = null; stop(c) }.also { Core.main.postDelayed(it, 20_000) }
                }
            }
        }

        private var idle: Runnable? = null
        fun stop(c: Context) { last = ""; TickReceiver.set(c, false); c.stopService(Intent(c, CoreService::class.java)) }
        val running get() = self != null
    }
}

/** Wakes the phone now and then while a title is being looked for: the engine sleeps with the phone. */
class TickReceiver : BroadcastReceiver() {
    override fun onReceive(c: Context, i: Intent) {
        c.getSystemService(PowerManager::class.java).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "SwiftTorr:tick").acquire(75_000)
        on = false
        if (CoreService.running) set(c, true)
    }

    companion object {
        private var on = false
        fun set(c: Context, want: Boolean) {
            if (want == on) return
            on = want
            val p = PendingIntent.getBroadcast(c, 7, Intent(c, TickReceiver::class.java), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
            val am = c.getSystemService(AlarmManager::class.java)
            if (want) am.setAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, SystemClock.elapsedRealtime() + 15 * 60_000, p) else am.cancel(p)
        }
    }
}

/** Start with the phone (Settings): continues what was downloading. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(c: Context, i: Intent) {
        if (!App.prefs(c).getBoolean("autostart", false)) return
        try { c.startForegroundService(Intent(c, CoreService::class.java)) } catch (e: Exception) { Log.w("SwiftTorr", e) }
    }
}
