package com.ebcache.tv

import android.app.Activity
import android.app.AlertDialog
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.widget.Button
import android.widget.EditText
import android.widget.Toast
import java.io.File

/** Settings screen: only the fields required for v0.2.0. */
class SettingsActivity : Activity() {
    private lateinit var etUpstream: EditText
    private lateinit var etPort: EditText
    private lateinit var btnCapacity: Button
    private lateinit var btnMode: Button
    private lateinit var btnAutoStart: Button
    private lateinit var btnToggle: Button
    private lateinit var btnClearCache: Button
    private lateinit var btnSave: Button
    private lateinit var btnBack: Button

    private val handler = Handler(Looper.getMainLooper())
    private val capacityOptions = intArrayOf(128, 256, 512, 1024, 2048)
    private val modeKeys = arrayOf("hybrid", "memory")
    private val modeLabels = arrayOf("混合缓存（推荐：内存 + 私有临时文件）", "内存缓存（仅使用内存）")

    private var capacityMib = Prefs.DEFAULT_CAPACITY_MIB
    private var cacheMode = Prefs.DEFAULT_MODE
    private var autoStart = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_settings)

        etUpstream = findViewById(R.id.etUpstream)
        etPort = findViewById(R.id.etPort)
        btnCapacity = findViewById(R.id.btnCapacity)
        btnMode = findViewById(R.id.btnMode)
        btnAutoStart = findViewById(R.id.btnAutoStart)
        btnToggle = findViewById(R.id.btnToggle)
        btnClearCache = findViewById(R.id.btnClearCache)
        btnSave = findViewById(R.id.btnSave)
        btnBack = findViewById(R.id.btnBack)
        listOf(btnCapacity, btnMode, btnAutoStart, btnToggle, btnClearCache, btnSave, btnBack)
            .forEach { it.useCustomFocusHighlight() }

        capacityMib = Prefs.capacityMib(this).takeIf { it in capacityOptions } ?: Prefs.DEFAULT_CAPACITY_MIB
        cacheMode = Prefs.mode(this).takeIf { it in modeKeys } ?: Prefs.DEFAULT_MODE
        autoStart = Prefs.autoStart(this)
        etUpstream.setText(Prefs.upstream(this))
        etPort.setText(Prefs.port(this).toString())
        updateOptionLabels()

        btnCapacity.setOnClickListener { showCapacityDialog() }
        btnMode.setOnClickListener { showModeDialog() }
        btnAutoStart.setOnClickListener {
            autoStart = !autoStart
            updateOptionLabels()
        }
        btnToggle.setOnClickListener { onToggleClicked() }
        btnClearCache.setOnClickListener { onClearCacheClicked() }
        btnSave.setOnClickListener { validateAndSave(showSuccessToast = true) }
        btnBack.setOnClickListener { onBackPressed() }
        updateRunningUi()
        if (currentFocus == null) etUpstream.requestFocus()
    }

    override fun onResume() {
        super.onResume()
        updateRunningUi()
    }

    override fun onDestroy() {
        handler.removeCallbacksAndMessages(null)
        super.onDestroy()
    }

    @Deprecated("Deprecated in Android")
    override fun onBackPressed() {
        // Convenient for remote-only users: keep valid edits when leaving.
        validateAndSave(showSuccessToast = false)
        @Suppress("DEPRECATION")
        super.onBackPressed()
    }

    private fun updateOptionLabels() {
        btnCapacity.text = getString(R.string.settings_capacity_value, capacityMib)
        btnMode.text = getString(
            R.string.settings_mode_value,
            if (cacheMode == "memory") "内存缓存" else "混合缓存（推荐）"
        )
        btnAutoStart.text = getString(
            R.string.settings_autostart_value,
            if (autoStart) "已开启" else "已关闭"
        )
    }

    private fun updateRunningUi() {
        val running = ServiceControl.isRunning()
        btnToggle.text = getString(if (running) R.string.action_stop_in_settings else R.string.action_start_in_settings)
    }

    private fun showCapacityDialog() {
        val checked = capacityOptions.indexOf(capacityMib).coerceAtLeast(0)
        val labels = capacityOptions.map { "$it MiB" }.toTypedArray()
        AlertDialog.Builder(this)
            .setTitle("缓存容量")
            .setSingleChoiceItems(labels, checked) { dialog, which ->
                capacityMib = capacityOptions[which]
                updateOptionLabels()
                dialog.dismiss()
            }
            .setNegativeButton("取消", null)
            .show()
    }

    private fun showModeDialog() {
        val checked = modeKeys.indexOf(cacheMode).coerceAtLeast(0)
        AlertDialog.Builder(this)
            .setTitle("缓存方式")
            .setSingleChoiceItems(modeLabels, checked) { dialog, which ->
                cacheMode = modeKeys[which]
                updateOptionLabels()
                dialog.dismiss()
            }
            .setNegativeButton("取消", null)
            .show()
    }

    private fun validateAndSave(showSuccessToast: Boolean): Boolean {
        val upstream = etUpstream.text.toString().trim()
        val upstreamError = UiFormat.validateUpstream(upstream)
        if (upstreamError != null) {
            Toast.makeText(this, upstreamError, Toast.LENGTH_SHORT).show()
            etUpstream.requestFocus()
            return false
        }
        val port = UiFormat.validatePort(etPort.text.toString())
        if (port == null) {
            Toast.makeText(this, "监听端口需为 1024-65535 的整数", Toast.LENGTH_SHORT).show()
            etPort.requestFocus()
            return false
        }
        Prefs.saveSettings(this, upstream, port, capacityMib, cacheMode, autoStart)
        if (showSuccessToast) {
            val msg = if (ServiceControl.isRunning()) "已保存，重启服务后生效" else "设置已保存"
            Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
        }
        return true
    }

    private fun onToggleClicked() {
        if (ServiceControl.isRunning()) {
            ServiceControl.stop(this)
            handler.postDelayed({ updateRunningUi() }, 300L)
            return
        }
        if (!validateAndSave(showSuccessToast = false)) return
        if (!ServiceControl.start(this)) {
            Toast.makeText(this, ServiceState.startError ?: "启动失败", Toast.LENGTH_SHORT).show()
        }
        handler.postDelayed({ updateRunningUi() }, 400L)
    }

    private fun onClearCacheClicked() {
        if (!ServiceControl.isRunning()) {
            doClearCache()
            updateRunningUi()
            return
        }
        AlertDialog.Builder(this)
            .setTitle("清理缓存")
            .setMessage("清理缓存需要先停止服务，是否继续？")
            .setPositiveButton("停止并清理") { _, _ ->
                ServiceControl.stop(this)
                waitStopThenClear(0)
            }
            .setNegativeButton("取消", null)
            .show()
    }

    private fun waitStopThenClear(attempt: Int) {
        if (ServiceControl.isRunning() && attempt < 50) {
            handler.postDelayed({ waitStopThenClear(attempt + 1) }, 100L)
            return
        }
        if (ServiceControl.isRunning()) {
            Toast.makeText(this, "服务仍在停止中，请稍后重试", Toast.LENGTH_SHORT).show()
            updateRunningUi()
            return
        }
        doClearCache()
        updateRunningUi()
    }

    private fun doClearCache() {
        // Only delete our own private subdirectory; never touch public storage.
        val dir = File(cacheDir, "ebcache")
        var removed = 0
        if (dir.exists()) {
            dir.listFiles()?.forEach { child ->
                if (child.deleteRecursively()) removed++
            }
        }
        val message = if (removed > 0) "已清理临时缓存" else "没有可清理的缓存文件"
        Toast.makeText(this, message, Toast.LENGTH_SHORT).show()
    }
}