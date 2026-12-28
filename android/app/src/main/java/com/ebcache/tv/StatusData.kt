package com.ebcache.tv

import org.json.JSONObject

/** Parsed subset of the JSON returned by Ebcachetv.statusJSON(). */
data class StatusData(
    val serviceRunning: Boolean = false,
    val upstreamConnected: Boolean = false,
    val activeSessions: Int = 0,
    val cacheCapacityBytes: Long = 0L,
    val cacheUsedBytes: Long = 0L,
    val contiguousForwardBytes: Long = 0L,
    val upstreamMbps: Double = 0.0,
    val downstreamMbps: Double = 0.0,
    val estimatedProtectionSeconds: Double? = null,
    val reconnectCount: Long = 0L,
    val cacheState: String = "",
    val cacheStateReason: String = "",
    val playbackUsingCache: Boolean = false,
    val mainPlaybackActive: Boolean = false,
    val upstreamReconnecting: Boolean = false,
    val authAbnormal: Boolean = false,
    val mediaAddressInvalid: Boolean = false,
    val lastError: String = ""
) {
    companion object {
        fun parse(json: String): StatusData {
            if (json.isBlank()) return StatusData()
            return try {
                val o = JSONObject(json)
                StatusData(
                    serviceRunning = o.optBoolean("serviceRunning", false),
                    upstreamConnected = o.optBoolean("upstreamConnected", false),
                    activeSessions = o.optInt("activeSessions", 0),
                    cacheCapacityBytes = o.optLong("cacheCapacityBytes", 0L),
                    cacheUsedBytes = o.optLong("cacheUsedBytes", 0L),
                    contiguousForwardBytes = o.optLong("contiguousForwardBytes", 0L),
                    upstreamMbps = o.optDouble("upstreamMbps", 0.0).takeUnless { it.isNaN() } ?: 0.0,
                    downstreamMbps = o.optDouble("downstreamMbps", 0.0).takeUnless { it.isNaN() } ?: 0.0,
                    estimatedProtectionSeconds =
                        if (o.isNull("estimatedProtectionSeconds")) null
                        else o.optDouble("estimatedProtectionSeconds").takeUnless { it.isNaN() },
                    reconnectCount = o.optLong("reconnectCount", 0L),
                    cacheState = o.optString("cacheState", ""),
                    cacheStateReason = o.optString("cacheStateReason", ""),
                    playbackUsingCache = o.optBoolean("playbackUsingCache", false),
                    mainPlaybackActive = o.optBoolean("mainPlaybackActive", false),
                    upstreamReconnecting = o.optBoolean("upstreamReconnecting", false),
                    authAbnormal = o.optBoolean("authAbnormal", false),
                    mediaAddressInvalid = o.optBoolean("mediaAddressInvalid", false),
                    lastError = o.optString("lastError", "")
                )
            } catch (_: Exception) {
                StatusData()
            }
        }
    }
}