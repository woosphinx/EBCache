package com.ebcache.tv

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.Build

/**
 * Optional boot auto-start. Android 12+ and vendor ROMs may block a foreground
 * service launch from BOOT_COMPLETED; in that case we record a pending flag and
 * the main screen retries once the user opens the app. No restriction bypass.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val action = intent.action ?: return
        if (action != Intent.ACTION_BOOT_COMPLETED &&
            action != Intent.ACTION_MY_PACKAGE_REPLACED
        ) {
            return
        }
        if (!Prefs.autoStart(context)) return
        if (Prefs.upstream(context).isBlank()) return
        Prefs.setServiceEnabled(context, true)
        try {
            val i = Intent(context, EbCacheService::class.java)
                .setAction(EbCacheService.ACTION_START)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(i)
            } else {
                context.startService(i)
            }
            Prefs.setBootPending(context, false)
        } catch (_: Throwable) {
            Prefs.setBootPending(context, true)
        }
    }
}