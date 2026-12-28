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
}