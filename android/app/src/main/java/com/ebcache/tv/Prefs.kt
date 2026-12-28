package com.ebcache.tv

import android.content.Context

/** Persistent user settings. No Emby credentials are ever stored here. */
object Prefs {
    private const val FILE = "ebcache_prefs"
    const val DEFAULT_PORT = 18096
    const val DEFAULT_CAPACITY_MIB = 512
    const val DEFAULT_MODE = "hybrid"

    private fun sp(context: Context) =
        context.applicationContext.getSharedPreferences(FILE, Context.MODE_PRIVATE)

    fun upstream(context: Context): String =
        sp(context).getString("upstream", "").orEmpty().trim()

    fun port(context: Context): Int = sp(context).getInt("port", DEFAULT_PORT)

    fun capacityMib(context: Context): Int =
        sp(context).getInt("capacity_mib", DEFAULT_CAPACITY_MIB)

    fun mode(context: Context): String =
        sp(context).getString("mode", DEFAULT_MODE) ?: DEFAULT_MODE

    fun autoStart(context: Context): Boolean =
        sp(context).getBoolean("auto_start", false)

    fun serviceEnabled(context: Context): Boolean =
        sp(context).getBoolean("service_enabled", false)

    fun setServiceEnabled(context: Context, enabled: Boolean) {
        sp(context).edit().putBoolean("service_enabled", enabled).apply()
    }

    fun bootPending(context: Context): Boolean =
        sp(context).getBoolean("boot_pending", false)

    fun setBootPending(context: Context, pending: Boolean) {
        sp(context).edit().putBoolean("boot_pending", pending).apply()
    }

    fun saveSettings(
        context: Context,
        upstream: String,
        port: Int,
        capacityMib: Int,
        mode: String,
        autoStart: Boolean
    ) {
        sp(context).edit()
            .putString("upstream", upstream.trim())
            .putInt("port", port)
            .putInt("capacity_mib", capacityMib)
            .putString("mode", mode)
            .putBoolean("auto_start", autoStart)
            .apply()
    }
}