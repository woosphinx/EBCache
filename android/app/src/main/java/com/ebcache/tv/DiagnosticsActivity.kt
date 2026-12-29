package com.ebcache.tv

import android.app.Activity
import android.content.Intent
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.View
import android.widget.Button
import android.widget.TextView
import com.ebcache.ebcachetv.Ebcachetv

/** Detailed diagnostics: session identifiers, file paths, pool accounting and logs. */
class DiagnosticsActivity : Activity() {
    private lateinit var tvDiagnostics: TextView
    private lateinit var tvError: TextView
    private lateinit var btnBack: Button
    private val handler = Handler(Looper.getMainLooper())
    private val refreshTask = object : Runnable {
        override fun run() {
            refresh()
            handler.postDelayed(this, 1000L)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_diagnostics)
        tvDiagnostics = findViewById(R.id.tvDiagnostics)
        tvError = findViewById(R.id.tvError)
        btnBack = findViewById(R.id.btnBack)
        btnBack.useCustomFocusHighlight()
        btnBack.setOnClickListener { finish() }
        refresh()
        if (currentFocus == null) btnBack.requestFocus()
    }

    override fun onResume() {
        super.onResume()
        handler.removeCallbacks(refreshTask)
        handler.post(refreshTask)
    }

    override fun onPause() {
        super.onPause()
        handler.removeCallbacks(refreshTask)
    }

    override fun onDestroy() {
        handler.removeCallbacksAndMessages(null)
        super.onDestroy()
    }

    private fun refresh() {
        val s = try {
            StatusData.parse(Ebcachetv.statusJSON())
        } catch (t: Throwable) {
            tvError.text = "读取诊断信息失败：${t.message?.take(120) ?: "未知错误"}"
            tvError.visibility = View.VISIBLE
            return
        }
        tvError.visibility = View.GONE
        val coreVersion = try { Ebcachetv.version() } catch (_: Throwable) { "未知" }
        val protocols = try { Ebcachetv.supportedFeedbackProtocols() } catch (_: Throwable) { "1" }
        val logs = if (s.recentLogs.isEmpty()) "（暂无日志）" else s.recentLogs.takeLast(16).joinToString("\n")
        tvDiagnostics.text = buildString {
            appendLine("版本信息")
            appendLine("Android 应用：${BuildConfig.VERSION_NAME} (${BuildConfig.VERSION_CODE})")
            appendLine("Go 核心：$coreVersion · 反馈协议：v$protocols")
            appendLine("Git 提交：${BuildConfig.GIT_COMMIT}")
            appendLine()
            appendLine("会话与文件")
            appendLine("服务状态：${if (s.serviceRunning) "运行中" else "已停止"}")
            appendLine("会话 ID：${s.sessionId.ifBlank { "—" }}")
            appendLine("媒体会话 ID：${s.mediaSessionId.ifBlank { "—" }}")
            appendLine("缓存状态：${UiFormat.cacheStateLabel(s.cacheState, s.cacheStateReason, s.playbackUsingCache)}")
            appendLine("状态原因：${s.cacheStateReason.ifBlank { "—" }}")
            appendLine("临时目录：${s.tempDir.ifBlank { "（内存模式或未启动）" }}")
            appendLine()
            appendLine("缓存池与预算")
            appendLine("全局缓存预算：${UiFormat.bytes(s.cacheCapacityBytes)}")
            appendLine("已用 / 预留：${UiFormat.bytes(s.cacheUsedBytes)} / ${UiFormat.bytes(s.cacheReservedBytes)}")
            appendLine("前向连续缓存：${UiFormat.bytes(s.contiguousForwardBytes)}（高水位 ${UiFormat.bytes(s.forwardHighWatermarkBytes)} / 低水位 ${UiFormat.bytes(s.forwardLowWatermarkBytes)}）")
            appendLine("临时文件逻辑大小：${UiFormat.bytes(s.tempFileLogicalBytes)}")
            appendLine("临时目录占用：${UiFormat.bytes(s.tempDirUsedBytes)}（预算 ${UiFormat.bytes(s.tempBudgetBytes)}，残留 ${UiFormat.bytes(s.tempResidualBytes)}）")
            appendLine("内存热缓存：${UiFormat.bytes(s.hotCacheBytes)}")
            appendLine("累计命中 / 丢弃：${UiFormat.bytes(s.cacheHitBytes)} / ${UiFormat.bytes(s.discardedBytes)}")
            appendLine()
            appendLine("上游与播放统计")
            appendLine("上游连接：${if (s.upstreamConnected) "已连接" else "未连接"}" + if (s.authAbnormal) "（认证异常）" else "")
            appendLine("上游 / 交付：${UiFormat.mbps(s.upstreamMbps)} / ${UiFormat.mbps(s.downstreamMbps)}")
            appendLine("预计码率：${s.estimatedBitrateMbps?.let { String.format(java.util.Locale.US, "%.2f Mbps", it) } ?: "未知（null）"}")
            appendLine("重连次数：${s.reconnectCount}")
            appendLine("饥饿次数 / 累计等待：${s.starvationCount} 次 / ${s.starvationDurationMs} ms")
            appendLine("最近错误：${s.lastError.ifBlank { "—" }}")
            appendLine()
            appendLine("协同调度（EmbyBond 可选）")
            appendLine("开关：${if (s.feedbackEnabled) "已开启" else "已关闭"}")
            appendLine("连接状态：${UiFormat.feedbackLabel(s.feedbackEnabled, s.feedbackState)}")
            appendLine("配对地址：${Prefs.pairingAddress(this@DiagnosticsActivity).ifBlank { "未配置" }}")
            appendLine("反馈端点：${s.feedbackEndpoint.ifBlank { "—" }}")
            appendLine("设备 ID：${s.feedbackDeviceId.ifBlank { "—" }}")
            appendLine("最近成功：${UiFormat.utcTime(s.feedbackLastSuccessAt)}")
            appendLine("反馈错误：${s.feedbackLastError.ifBlank { "—" }}")
            appendLine()
            appendLine("最近日志")
            appendLine(logs)
        }
    }
}