package com.ebcache.tv

import android.content.Context
import android.content.Intent
import android.os.Build
import android.widget.Button

/** Disable the API 26+ system focus overlay so our selector ring stays crisp. */
fun Button.useCustomFocusHighlight() {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
        defaultFocusHighlightEnabled = false
    }
}

/** Shared start/stop commands used by the main screen and settings screen. */
object ServiceState {
    @Volatile
    var startError: String? = null
}

object ServiceControl {
    fun isRunning(): Boolean = EbCacheService.isRunning

    /** Starts the foreground service. Caller must have saved a valid upstream/port. */
    fun start(context: Context): Boolean {
        Prefs.setServiceEnabled(context, true)
        ServiceState.startError = null
        val intent = Intent(context, EbCacheService::class.java)
            .setAction(EbCacheService.ACTION_START)
        return try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent)
            } else {
                context.startService(intent)
            }
            true
        } catch (t: Throwable) {
            Prefs.setServiceEnabled(context, false)
            ServiceState.startError =
                "系统限制启动后台服务：${t.message?.take(120) ?: "未知错误"}"
            false
        }
    }

    fun stop(context: Context) {
        Prefs.setServiceEnabled(context, false)
        ServiceState.startError = null
        context.stopService(Intent(context, EbCacheService::class.java))
    }
}