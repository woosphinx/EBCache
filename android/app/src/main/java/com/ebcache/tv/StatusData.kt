package com.ebcache.tv

import org.json.JSONArray
import org.json.JSONObject

/** Parsed subset of the JSON returned by Ebcachetv.statusJSON(). */
data class StatusData(
    val serviceRunning: Boolean = false,
    val upstreamConnected: Boolean = false,
    val activeSessions: Int = 0,
    val cacheCapacityBytes: Long = 0L,
    val cacheUsedBytes: Long = 0L,
    val cacheReservedBytes: Long = 0L,
    val tempFileLogicalBytes: Long = 0L,
    val hotCacheBytes: Long = 0L,
    val tempDirUsedBytes: Long = 0L,
    val tempBudgetBytes: Long = 0L,
    val tempResidualBytes: Long = 0L,
    val contiguousForwardBytes: Long = 0L,
    val forwardHighWatermarkBytes: Long = 0L,
    val forwardLowWatermarkBytes: Long = 0L,
    val upstreamMbps: Double = 0.0,
    val downstreamMbps: Double = 0.0,
    val estimatedBitrateMbps: Double? = null,
    val estimatedProtectionSeconds: Double? = null,
    val reconnectCount: Long = 0L,
    val starvationCount: Long = 0L,
    val starvationDurationMs: Long = 0L,
    val cacheState: String = "",
    val cacheStateReason: String = "",
    val playbackUsingCache: Boolean = false,
    val mainPlaybackActive: Boolean = false,
    val upstreamReconnecting: Boolean = false,
    val authAbnormal: Boolean = false,
    val mediaAddressInvalid: Boolean = false,
    val cacheHitBytes: Long = 0L,
    val discardedBytes: Long = 0L,
    val feedbackEnabled: Boolean = false,
    val feedbackState: String = "",
    val feedbackLastError: String = "",
    val feedbackLastSuccessAt: Long = 0L,
    val feedbackDeviceId: String = "",
    val feedbackEndpoint: String = "",
    val sessionId: String = "",
    val mediaSessionId: String = "",
    val tempDir: String = "",
    val recentLogs: List<String> = emptyList(),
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
                    cacheReservedBytes = o.optLong("cacheReservedBytes", 0L),
                    tempFileLogicalBytes = o.optLong("tempFileLogicalBytes", 0L),
                    hotCacheBytes = o.optLong("hotCacheBytes", 0L),
                    tempDirUsedBytes = o.optLong("tempDirUsedBytes", 0L),
                    tempBudgetBytes = o.optLong("tempBudgetBytes", 0L),
                    tempResidualBytes = o.optLong("tempResidualBytes", 0L),
                    contiguousForwardBytes = o.optLong("contiguousForwardBytes", 0L),
                    forwardHighWatermarkBytes = o.optLong("forwardHighWatermarkBytes", 0L),
                    forwardLowWatermarkBytes = o.optLong("forwardLowWatermarkBytes", 0L),
                    upstreamMbps = o.optDouble("upstreamMbps", 0.0).takeUnless { it.isNaN() } ?: 0.0,
                    downstreamMbps = o.optDouble("downstreamMbps", 0.0).takeUnless { it.isNaN() } ?: 0.0,
                    estimatedBitrateMbps =
                        if (o.isNull("estimatedBitrateMbps")) null
                        else o.optDouble("estimatedBitrateMbps").takeUnless { it.isNaN() },
                    estimatedProtectionSeconds =
                        if (o.isNull("estimatedProtectionSeconds")) null
                        else o.optDouble("estimatedProtectionSeconds").takeUnless { it.isNaN() },
                    reconnectCount = o.optLong("reconnectCount", 0L),
                    starvationCount = o.optLong("starvationCount", 0L),
                    starvationDurationMs = o.optLong("starvationDurationMs", 0L),
                    cacheState = o.optString("cacheState", ""),
                    cacheStateReason = o.optString("cacheStateReason", ""),
                    playbackUsingCache = o.optBoolean("playbackUsingCache", false),
                    mainPlaybackActive = o.optBoolean("mainPlaybackActive", false),
                    upstreamReconnecting = o.optBoolean("upstreamReconnecting", false),
                    authAbnormal = o.optBoolean("authAbnormal", false),
                    mediaAddressInvalid = o.optBoolean("mediaAddressInvalid", false),
                    cacheHitBytes = o.optLong("cacheHitBytes", 0L),
                    discardedBytes = o.optLong("discardedBytes", 0L),
                    feedbackEnabled = o.optBoolean("feedbackEnabled", false),
                    feedbackState = o.optString("feedbackState", ""),
                    feedbackLastError = o.optString("feedbackLastError", ""),
                    feedbackLastSuccessAt = o.optLong("feedbackLastSuccessAt", 0L),
                    feedbackDeviceId = o.optString("feedbackDeviceId", ""),
                    feedbackEndpoint = o.optString("feedbackEndpoint", ""),
                    sessionId = o.optString("sessionId", ""),
                    mediaSessionId = o.optString("mediaSessionId", ""),
                    tempDir = o.optString("tempDir", ""),
                    recentLogs = parseStringList(o.optJSONArray("recentLogs")),
                    lastError = o.optString("lastError", "")
                )
            } catch (_: Exception) {
                StatusData()
            }
        }

        private fun parseStringList(array: JSONArray?): List<String> {
            if (array == null) return emptyList()
            val out = ArrayList<String>(array.length())
            for (i in 0 until array.length()) {
                val s = array.optString(i, "")
                if (s.isNotBlank()) out.add(s)
            }
            return out
        }
    }
}
