package app.swifttorr

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import org.json.JSONObject

/** Notifications: one that runs with the background service, and short ones when something is done. */
object Notes {
    const val RUN = 1
    private const val CH_RUN = "running"
    private const val CH_DONE = "done"
    private var seq = 100

    private fun nm(c: Context) = c.getSystemService(NotificationManager::class.java)!!

    fun channels(c: Context) {
        nm(c).createNotificationChannel(NotificationChannel(CH_RUN, "Running in the background", NotificationManager.IMPORTANCE_LOW).apply {
            description = "Progress while something downloads, streams or is searched for"
            setShowBadge(false)
        })
        nm(c).createNotificationChannel(NotificationChannel(CH_DONE, "Finished and found", NotificationManager.IMPORTANCE_DEFAULT).apply {
            description = "A download is complete, or something you are waiting for was found"
        })
    }

    fun allowed(c: Context) = nm(c).areNotificationsEnabled() &&
        (Build.VERSION.SDK_INT < 33 || c.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED)

    fun appIntent(c: Context, tab: String): PendingIntent = PendingIntent.getActivity(c, tab.hashCode(),
        Intent(c, MainActivity::class.java).putExtra("tab", tab).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)

    fun done(c: Context, title: String, body: String, kind: String) {
        channels(c)
        val n = Notification.Builder(c, CH_DONE).setSmallIcon(R.drawable.ic_notify).setColor(0xFF2B7BFF.toInt())
            .setContentTitle(title).setContentText(body).setStyle(Notification.BigTextStyle().bigText(body))
            .setAutoCancel(true).setContentIntent(appIntent(c, if (kind == "done") "dl" else "search")).build()
        nm(c).notify(++seq, n)
    }

    /** A video became ready while the app was in the background, where Android opens no screens. */
    fun ready(c: Context, title: String, open: Intent) {
        channels(c)
        val n = Notification.Builder(c, CH_DONE).setSmallIcon(R.drawable.ic_notify).setColor(0xFF2B7BFF.toInt())
            .setContentTitle("Ready to play").setContentText(title).setAutoCancel(true)
            .setContentIntent(PendingIntent.getActivity(c, ++seq, open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)).build()
        nm(c).notify(++seq, n)
    }

    private fun rate(v: Double): String = when {
        v < 1024 -> "0 KB/s"
        v < 1048576 -> "%.0f KB/s".format(v / 1024)
        else -> "%.1f MB/s".format(v / 1048576)
    }

    fun running(c: Context, s: JSONObject): Notification {
        channels(c)
        val dl = s.optInt("downloading"); val seed = s.optInt("seeding"); val st = s.optInt("streaming")
        val wait = s.optInt("waiting"); val w = s.optInt("watches"); val paused = s.optInt("paused")
        val pct = s.optInt("progress", -1); val one = s.optString("name")
        val title = when {
            dl == 1 && one.isNotEmpty() -> one
            dl > 0 -> "Downloading $dl " + if (dl == 1) "file" else "files"
            st > 0 -> "Streaming"
            seed > 0 -> "Sharing $seed finished " + if (seed == 1) "download" else "downloads"
            wait > 0 -> "Waiting for Wi-Fi"
            w > 0 -> "Looking for $w " + if (w == 1) "title" else "titles"
            else -> "SwiftTorr"
        }
        val text = when {
            dl > 0 -> (if (pct >= 0) "$pct%, " else "") + "↓ ${rate(s.optDouble("down", 0.0))}, ↑ ${rate(s.optDouble("up", 0.0))}"
            st > 0 || seed > 0 -> "↓ ${rate(s.optDouble("down", 0.0))}, ↑ ${rate(s.optDouble("up", 0.0))}"
            wait > 0 -> "$wait " + (if (wait == 1) "download continues" else "downloads continue") + " when Wi-Fi is back"
            w > 0 -> "You get told when something is found"
            else -> "Ready"
        }
        val b = Notification.Builder(c, CH_RUN).setSmallIcon(R.drawable.ic_notify).setColor(0xFF2B7BFF.toInt())
            .setContentTitle(title).setContentText(text).setOngoing(true).setOnlyAlertOnce(true).setShowWhen(false)
            .setCategory(Notification.CATEGORY_PROGRESS).setContentIntent(appIntent(c, if (dl + seed + wait > 0) "dl" else "search"))
        if (dl > 0) b.setProgress(100, maxOf(pct, 0), pct < 0)
        if (Build.VERSION.SDK_INT >= 31) b.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
        fun act(label: String, a: String) = b.addAction(Notification.Action.Builder(null, label,
            PendingIntent.getService(c, a.hashCode(), Intent(c, CoreService::class.java).setAction(a), PendingIntent.FLAG_IMMUTABLE)).build())
        if (dl + seed + wait > 0) act("Pause all", CoreService.PAUSE) else if (paused > 0) act("Resume all", CoreService.RESUME)
        act("Quit", CoreService.QUIT)
        return b.build()
    }

    fun post(c: Context, s: JSONObject) = nm(c).notify(RUN, running(c, s))
}
