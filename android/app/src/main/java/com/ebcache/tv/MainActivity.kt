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

/** TV status screen prioritized for playback: service, address, cache, co-scheduling. */
class MainActivity : Activity() {
    private lateinit var tvServiceStatus: TextView
    private lateinit var tvPlaybackCacheStatus: TextView
    private lateinit var tvLocalAddress: TextView
    private lateinit var tvCacheUsage: TextView
    private lateinit var tvContiguous: TextView
    private lateinit var tvProtection: TextView
    private lateinit var tvCoScheduling: TextView
    private lateinit var tvVersion: TextView
    private lateinit var tvError: TextView
    private lateinit var tvHint: TextView
    private lateinit var btnToggle: Button
    private lateinit var btnSettings: Button
    private lateinit var btnDiagnostics: Button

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
        tvPlaybackCacheStatus = findViewById(R.id.tvPlaybackCacheStatus)
        tvLocalAddress = findViewById(R.id.tvLocalAddress)
        tvCacheUsage = findViewById(R.id.tvCacheUsage)
        tvContiguous = findViewById(R.id.tvContiguous)
        tvProtection = findViewById(R.id.tvProtection)
        tvCoScheduling = findViewById(R.id.tvCoScheduling)
        tvVersion = findViewById(R.id.tvVersion)
        tvError = findViewById(R.id.tvError)
        tvHint = findViewById(R.id.tvHint)
        btnToggle = findViewById(R.id.btnToggle)
        btnSettings = findViewById(R.id.btnSettings)
        btnDiagnostics = findViewById(R.id.btnDiagnostics)
        btnToggle.useCustomFocusHighlight()
        btnSettings.useCustomFocusHighlight()
        btnDiagnostics.useCustomFocusHighlight()

        try {
            tvVersion.text = "EBCache ${Ebcachetv.version()} · 仅监听 127.0.0.1"
        } catch (_: Throwable) {
            tvVersion.text = "EBCache 0.4.0 · 仅监听 127.0.0.1"
        }
        tvHint.text = getString(R.string.main_hint)

        btnToggle.setOnClickListener { onToggleClicked() }
        btnSettings.setOnClickListener {
            startActivity(Intent(this, SettingsActivity::class.java))
        }
        btnDiagnostics.setOnClickListener {
            startActivity(Intent(this, DiagnosticsActivity::class.java))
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
            status = StatusData.parse(Ebcachetv.statusJSON())
        } catch (t: Throwable) {
            tvServiceStatus.text = "缓存核心不可用"
            tvPlaybackCacheStatus.text = "未使用缓存"
            tvCoScheduling.text = "—"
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
        tvLocalAddress.text = "http://127.0.0.1:${Prefs.port(this)}"
        tvCacheUsage.text =
            "${UiFormat.bytes(status.cacheUsedBytes)} / ${UiFormat.bytes(status.cacheCapacityBytes)}"
        tvContiguous.text = UiFormat.bytes(status.contiguousForwardBytes)
        tvProtection.text = UiFormat.protection(status.estimatedProtectionSeconds)
        tvCoScheduling.text =
            UiFormat.feedbackLabel(status.feedbackEnabled, status.feedbackState)
        tvPlaybackCacheStatus.text = UiFormat.cacheStateLabel(
            status.cacheState, status.cacheStateReason, status.playbackUsingCache
        )

        val err = startError ?: status.lastError.takeIf { it.isNotBlank() }
        tvError.text = err.orEmpty()
        tvError.visibility = if (err.isNullOrBlank()) View.GONE else View.VISIBLE
        btnToggle.text = getString(if (running) R.string.action_stop else R.string.action_start)
    }
}