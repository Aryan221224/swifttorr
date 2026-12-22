package app.swifttorr

import android.app.Activity
import android.app.Application
import android.content.Context
import android.os.Build
import android.os.Bundle
import android.util.Log
import java.io.File
import java.lang.ref.WeakReference

class App : Application() {
    override fun onCreate() {
        super.onCreate()
        if (processName().contains(":")) return // the private window has its own process
        Core.init(this)
        keepCrashes()
        registerActivityLifecycleCallbacks(object : ActivityLifecycleCallbacks {
            override fun onActivityResumed(a: Activity) { top = WeakReference(a) }
            override fun onActivityPaused(a: Activity) { if (top?.get() === a) top = null }
            override fun onActivityCreated(a: Activity, b: Bundle?) { open.add(WeakReference(a)) }
            override fun onActivityDestroyed(a: Activity) { open.removeAll { it.get() == null || it.get() === a } }
            override fun onActivityStarted(a: Activity) {}
            override fun onActivityStopped(a: Activity) {}
            override fun onActivitySaveInstanceState(a: Activity, b: Bundle) {}
        })
    }

    override fun onTrimMemory(level: Int) {
        super.onTrimMemory(level)
        if (level >= TRIM_MEMORY_BACKGROUND || level == TRIM_MEMORY_RUNNING_CRITICAL) Core.async("trim")
    }

    /** An error that ends the app is kept in the log file, so it can be shared from About. */
    private fun keepCrashes() {
        val next = Thread.getDefaultUncaughtExceptionHandler()
        Thread.setDefaultUncaughtExceptionHandler { t, e ->
            try {
                File(filesDir, "config").mkdirs()
                File(filesDir, "config/swifttorr.log").appendText("app error in ${t.name}: ${Log.getStackTraceString(e)}\n")
            } catch (_: Throwable) {
            }
            next?.uncaughtException(t, e)
        }
    }

    companion object {
        /** The screen in front, if any. */
        @Volatile var top: WeakReference<Activity>? = null
        val open = java.util.concurrent.CopyOnWriteArrayList<WeakReference<Activity>>()

        fun processName(): String =
            if (Build.VERSION.SDK_INT >= 28) getProcessName()
            else try { File("/proc/self/cmdline").readText().trim('\u0000', ' ') } catch (_: Exception) { "" }

        fun prefs(c: Context) = c.getSharedPreferences("app", Context.MODE_PRIVATE)!!
    }
}
