package com.ebcache.tv

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.View
import android.widget.Button
import android.widget.TextView
import android.widget.Toast
import com.ebcache.ebcachetv.Ebcachetv

/** Minimal TV status screen: status fields, start/stop, and settings entry. */
class MainActivity : Activity() {
    private lateinit var tvServiceStatus: TextView
    private lateinit var tvUpstreamStatus: TextView
    private lateinit var tvPlaybackCacheStatus: TextView
    private lateinit var tvUpstreamAddress: TextView
    private lateinit var tvLocalAddress: TextView
    private lateinit var tvCacheUsage: TextView
    private lateinit var tvDownloadRate: TextView
    private lateinit var tvContiguous: TextView
    private lateinit var tvReconnectCount: TextView
    private lateinit var tvProtection: TextView
    private lateinit var tvVersion: TextView
    private lateinit var tvError: TextView
    private lateinit var tvHint: TextView
    private lateinit var btnToggle: Button
    private lateinit var btnSettings: Button

    private val handler = Handler(Looper.getMainLooper())
    private val refreshTask = object : Runnable {
        override fun run() {
            refreshUi()
            handler.postDelayed(this, 1000L)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)

        tvServiceStatus = findViewById(R.id.tvServiceStatus)
        tvUpstreamStatus = findViewById(R.id.tvUpstreamStatus)
        tvPlaybackCacheStatus = findViewById(R.id.tvPlaybackCacheStatus)
        tvUpstreamAddress = findViewById(R.id.tvUpstreamAddress)
        tvLocalAddress = findViewById(R.id.tvLocalAddress)
        tvCacheUsage = findViewById(R.id.tvCacheUsage)
        tvDownloadRate = findViewById(R.id.tvDownloadRate)
        tvContiguous = findViewById(R.id.tvContiguous)
        tvReconnectCount = findViewById(R.id.tvReconnectCount)
        tvProtection = findViewById(R.id.tvProtection)
        tvVersion = findViewById(R.id.tvVersion)
        tvError = findViewById(R.id.tvError)
        tvHint = findViewById(R.id.tvHint)
        btnToggle = findViewById(R.id.btnToggle)
        btnSettings = findViewById(R.id.btnSettings)
        btnToggle.useCustomFocusHighlight()
        btnSettings.useCustomFocusHighlight()

        try {
            tvVersion.text = "EBCache ${Ebcachetv.version()} · 仅监听 127.0.0.1"
        } catch (_: Throwable) {
            tvVersion.text = "EBCache 0.3.0 · 仅监听 127.0.0.1"
        }
        tvHint.text = getString(R.string.main_hint)

        btnToggle.setOnClickListener { onToggleClicked() }
        btnSettings.setOnClickListener {
            startActivity(Intent(this, SettingsActivity::class.java))
        }
        requestNotificationPermissionIfNeeded()
    }

    override fun onResume() {
        super.onResume()
        tryStartPendingBoot()
        refreshUi()
        handler.removeCallbacks(refreshTask)
        handler.postDelayed(refreshTask, 1000L)
        if (currentFocus == null) btnToggle.requestFocus()
    }

    override fun onPause() {
        super.onPause()
        handler.removeCallbacks(refreshTask)
    }

    private fun requestNotificationPermissionIfNeeded() {
        if (Build.VERSION.SDK_INT >= 33 &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) !=
            PackageManager.PERMISSION_GRANTED
        ) {
            try {
                requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), 101)
            } catch (_: Throwable) {
            }
        }
    }

    private fun tryStartPendingBoot() {
        if (Prefs.bootPending(this) &&
            Prefs.autoStart(this) &&
            !ServiceControl.isRunning() &&
            Prefs.upstream(this).isNotBlank()
        ) {
            Prefs.setBootPending(this, false)
            ServiceControl.start(this)
        }
    }

    private fun onToggleClicked() {
        if (ServiceControl.isRunning()) {
            ServiceControl.stop(this)
            handler.postDelayed({ refreshUi() }, 300L)
            return
        }
        val upstreamError = UiFormat.validateUpstream(Prefs.upstream(this))
        if (upstreamError != null) {
            Toast.makeText(this, "请先在设置中填写有效的上游地址", Toast.LENGTH_SHORT).show()
            startActivity(Intent(this, SettingsActivity::class.java))
            return
        }
        if (Prefs.port(this) !in 1024..65535) {
            Toast.makeText(this, "端口设置无效，请进入设置修改", Toast.LENGTH_SHORT).show()
            startActivity(Intent(this, SettingsActivity::class.java))
            return
        }
        ServiceControl.start(this)
        handler.postDelayed({ refreshUi() }, 400L)
    }

    private fun refreshUi() {
        val status: StatusData
        try {
            Ebcachetv.touch()
            status = StatusData.parse(Ebcachetv.statusJSON())
        } catch (t: Throwable) {
            tvServiceStatus.text = "缓存核心不可用"
            tvUpstreamStatus.text = "未启动"
            tvPlaybackCacheStatus.text = "未使用缓存"
            tvError.text = "缓存核心加载失败：${t.message?.take(120) ?: "未知错误"}"
            tvError.visibility = View.VISIBLE
            btnToggle.text = getString(R.string.action_start)
            return
        }
        val running = status.serviceRunning
        val startError = ServiceState.startError?.takeIf { it.isNotBlank() }

        tvServiceStatus.text = when {
            running -> getString(R.string.state_running)
            startError != null -> getString(R.string.state_start_failed)
            else -> getString(R.string.state_stopped)
        }
        tvUpstreamStatus.text = when {
            !running -> getString(R.string.upstream_not_started)
            status.upstreamConnected -> getString(R.string.upstream_connected)
            status.upstreamReconnecting ||
                status.cacheState == "upstream_reconnecting" ||
                status.cacheState == "upstream_error_using_cache" -> getString(R.string.upstream_reconnecting)
            status.activeSessions == 0 -> getString(R.string.upstream_waiting)
            else -> getString(R.string.upstream_reconnecting)
        }
        tvPlaybackCacheStatus.text = when (status.cacheState) {
            "service_stopped" -> "服务未启动"
            "waiting_playback" -> "等待播放"
            "building" -> "缓存建立中"
            "accelerating" -> "缓存加速中"
            "sufficient" -> "缓存充足"
            "upstream_error_using_cache" -> "上游异常，使用已有缓存"
            "upstream_reconnecting" -> "上游重新连接中"
            "not_using_cache" ->
                if (status.cacheStateReason.isBlank()) "当前播放未使用缓存"
                else "当前播放未使用缓存（${status.cacheStateReason}）"
            else -> if (status.playbackUsingCache) "缓存加速中" else "等待播放"
        }
        tvUpstreamAddress.text = Prefs.upstream(this).ifBlank { getString(R.string.not_configured) }
        tvLocalAddress.text = "http://127.0.0.1:${Prefs.port(this)}"
        tvCacheUsage.text =
            "${UiFormat.bytes(status.cacheUsedBytes)} / ${UiFormat.bytes(status.cacheCapacityBytes)}"
        tvDownloadRate.text =
            "${UiFormat.mbps(status.upstreamMbps)}（交付 ${UiFormat.mbps(status.downstreamMbps)}）"
        tvContiguous.text = UiFormat.bytes(status.contiguousForwardBytes)
        tvReconnectCount.text = status.reconnectCount.toString()
        tvProtection.text = UiFormat.protection(status.estimatedProtectionSeconds)

        val err = startError ?: status.lastError.takeIf { it.isNotBlank() }
        tvError.text = err.orEmpty()
        tvError.visibility = if (err.isNullOrBlank()) View.GONE else View.VISIBLE
        btnToggle.text = getString(if (running) R.string.action_stop else R.string.action_start)
    }
}