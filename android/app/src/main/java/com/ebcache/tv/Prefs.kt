package com.ebcache.tv

import android.content.Context
import java.util.UUID

/** Persistent user settings. Emby/pairing credentials are never stored here. */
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

    fun feedbackEnabled(context: Context): Boolean =
        sp(context).getBoolean("feedback_enabled", false)

    fun setFeedbackEnabled(context: Context, enabled: Boolean) {
        sp(context).edit().putBoolean("feedback_enabled", enabled).apply()
    }

    fun pairingAddress(context: Context): String =
        sp(context).getString("pairing_address", "").orEmpty().trim()

    fun setPairingAddress(context: Context, address: String) {
        sp(context).edit().putString("pairing_address", address.trim()).apply()
    }

    /** Random non-hardware device id, generated once and persisted privately. */
    fun deviceId(context: Context): String {
        val existing = sp(context).getString("device_id", "").orEmpty().trim()
        if (existing.isNotEmpty()) return existing
        val generated = UUID.randomUUID().toString()
        sp(context).edit().putString("device_id", generated).apply()
        return generated
    }

    fun saveSettings(
        context: Context,
        upstream: String,
        port: Int,
        capacityMib: Int,
        mode: String,
        autoStart: Boolean,
        feedbackEnabled: Boolean,
        pairingAddress: String
    ) {
        sp(context).edit()
            .putString("upstream", upstream.trim())
            .putInt("port", port)
            .putInt("capacity_mib", capacityMib)
            .putString("mode", mode)
            .putBoolean("auto_start", autoStart)
            .putBoolean("feedback_enabled", feedbackEnabled)
            .putString("pairing_address", pairingAddress.trim())
            .apply()
    }
}
