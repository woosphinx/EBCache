package com.ebcache.tv

import java.net.URI
import java.util.Locale
import kotlin.math.roundToLong

/** Pure formatting and validation helpers shared by the UI and JVM unit tests. */
object UiFormat {
    fun bytes(bytes: Long): String {
        if (bytes <= 0L) return "0 B"
        val unit = 1024.0
        return when {
            bytes < 1024L -> "$bytes B"
            bytes < 1024L * 1024L -> String.format(Locale.US, "%.0f KiB", bytes / unit)
            bytes < 1024L * 1024L * 1024L ->
                String.format(Locale.US, "%.1f MiB", bytes / (unit * unit))
            else ->
                String.format(Locale.US, "%.2f GiB", bytes / (unit * unit * unit))
        }
    }

    fun mbps(value: Double): String = String.format(Locale.US, "%.1f Mbps", value)

    fun protection(seconds: Double?): String {
        if (seconds == null || seconds.isNaN() || seconds < 0) return "未知（码率未知）"
        val s = seconds.roundToLong()
        return when {
            s < 60L -> "$s 秒"
            s < 3600L -> "${s / 60} 分 ${s % 60} 秒"
            else -> "${s / 3600} 小时 ${(s % 3600) / 60} 分"
        }
    }

    /** Returns a Chinese error message, or null when the upstream URL is usable. */
    fun validateUpstream(raw: String): String? {
        val s = raw.trim()
        if (s.isEmpty()) return "请填写上游服务器地址"
        if (!s.startsWith("http://", ignoreCase = true) &&
            !s.startsWith("https://", ignoreCase = true)
        ) {
            return "上游地址必须以 http:// 或 https:// 开头"
        }
        if (s.contains('?') || s.contains('#')) return "上游地址不能包含 ? 或 #"
        if (s.any { it.isWhitespace() }) return "上游地址不能包含空格"
        return try {
            val u = URI(s)
            val scheme = u.scheme?.lowercase(Locale.US)
            if (scheme != "http" && scheme != "https") {
                return "上游地址必须以 http:// 或 https:// 开头"
            }
            if (u.host.isNullOrBlank()) return "上游地址缺少主机名"
            if (u.userInfo != null) return "上游地址不能包含账号密码"
            if (u.port != -1 && u.port !in 1..65535) return "上游端口无效"
            null
        } catch (_: Exception) {
            "上游地址格式无效"
        }
    }

    /** Returns the parsed loopback port (1024..65535), or null when invalid. */
    fun validatePort(text: String): Int? =
        text.trim().toIntOrNull()?.takeIf { it in 1024..65535 }

    /** Returns a Chinese error message, or null when the pairing address is usable. */
    fun validatePairingAddress(raw: String): String? {
        val base = validateUpstream(raw)
        if (base != null) return base.replace("上游地址", "配对地址")
        val s = raw.trim()
        if (s.contains('?')) return "配对地址不能包含 ?"
        return null
    }

    fun cacheStateLabel(state: String, reason: String, usingCache: Boolean): String = when (state) {
        "service_stopped" -> "服务未启动"
        "waiting_playback" -> "等待播放"
        "building" -> "缓存建立中"
        "accelerating" -> "缓存加速中"
        "sufficient", "cache_sufficient" -> "缓存充足"
        "normal_prefetch" -> "正常预读中"
        "waiting_upstream" -> "等待上游数据"
        "downstream_paused" -> "下游暂停读取（缓存待命）"
        "cache_starving" -> "缓存饥饿（等待上游）"
        "upstream_error_using_cache" -> "上游异常，使用已有缓存"
        "upstream_reconnecting" -> "上游重新连接中"
        "playback_ended" -> "播放已结束"
        "not_using_cache" ->
            if (reason.isBlank()) "当前播放未使用缓存" else "当前播放未使用缓存（$reason）"
        else -> if (usingCache) "缓存工作中" else "等待播放"
    }

    fun feedbackLabel(enabled: Boolean, state: String): String {
        if (!enabled) return "未开启（独立缓存）"
        return when (state) {
            "disabled" -> "未开启"
            "not_configured" -> "未配置配对地址"
            "idle" -> "待机（等待播放）"
            "connecting" -> "正在发送反馈"
            "connected" -> "已连接 EmbyBond"
            "backoff" -> "连接中断，退避重试中"
            "auth_failed" -> "认证失败，请重新配对"
            "unsupported" -> "路由器 EmbyBond 版本不支持"
            "waiting_media_id" -> "等待播放器媒体标识"
            else -> "未配对或等待连接"
        }
    }

    fun utcTime(epochMillis: Long): String {
        if (epochMillis <= 0L) return "—"
        val fmt = java.text.SimpleDateFormat("yyyy-MM-dd HH:mm:ss", Locale.US)
        fmt.timeZone = java.util.TimeZone.getDefault()
        return fmt.format(java.util.Date(epochMillis))
    }
}