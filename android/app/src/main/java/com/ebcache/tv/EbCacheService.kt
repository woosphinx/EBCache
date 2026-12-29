package com.ebcache.tv

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import com.ebcache.ebcachetv.Ebcachetv
import org.json.JSONObject
import java.io.File

/**
 * Foreground service that owns the Go cache proxy lifecycle. It declares the
 * honest "specialUse" foreground type (not mediaPlayback: EBCache is a local
 * cache proxy, not a media player).
 */
class EbCacheService : Service() {
    companion object {
        const val ACTION_START = "com.ebcache.tv.action.START"
        const val ACTION_STOP = "com.ebcache.tv.action.STOP"
        private const val CHANNEL_ID = "ebcache_service"
        private const val NOTIFICATION_ID = 18096

        @Volatile
        var isRunning: Boolean = false
            private set
    }

    private val handler = Handler(Looper.getMainLooper())
    private var started = false

    private val ticker = object : Runnable {
        override fun run() {
            if (!started) return
            updateNotification()
            handler.postDelayed(this, 2000L)
        }
    }

    override fun onCreate() {
        super.onCreate()
        createNotificationChannel()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            stopProxy()
            stopForegroundCompat()
            stopSelf()
            return START_NOT_STICKY
        }
        // Restored by the system (null intent) or explicit START: only run when
        // the user still wants the service enabled.
        if (!Prefs.serviceEnabled(this)) {
            stopSelf()
            return START_NOT_STICKY
        }
        startForegroundCompat(buildNotification(getString(R.string.notif_starting)))
        if (!started) startProxy()
        return START_STICKY
    }

    private fun createNotificationChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val manager = getSystemService(NotificationManager::class.java)
        val channel = NotificationChannel(
            CHANNEL_ID,
            getString(R.string.notif_channel_name),
            NotificationManager.IMPORTANCE_LOW
        ).apply {
            description = getString(R.string.notif_channel_desc)
            setShowBadge(false)
            setSound(null, null)
            enableVibration(false)
        }
        manager.createNotificationChannel(channel)
    }

    private fun buildNotification(text: String): Notification {
        val intent = Intent(this, MainActivity::class.java)
        val pending = PendingIntent.getActivity(
            this,
            0,
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        val builder = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            Notification.Builder(this, CHANNEL_ID)
        } else {
            Notification.Builder(this)
        }
        return builder
            .setSmallIcon(R.drawable.ic_stat_ebcache)
            .setContentTitle(getString(R.string.app_name))
            .setContentText(text)
            .setContentIntent(pending)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setShowWhen(false)
            .setCategory(Notification.CATEGORY_SERVICE)
            .build()
    }

    private fun startForegroundCompat(notification: Notification) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(
                NOTIFICATION_ID,
                notification,
                ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE
            )
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    private fun stopForegroundCompat() {
        stopForeground(STOP_FOREGROUND_REMOVE)
    }

    private fun startProxy() {
        ServiceState.startError = null
        val upstream = Prefs.upstream(this)
        if (upstream.isBlank()) {
            fail(getString(R.string.err_no_upstream))
            return
        }
        val port = Prefs.port(this)
        if (port !in 1024..65535) {
            fail(getString(R.string.err_bad_port))
            return
        }
        val tempDir = File(cacheDir, "ebcache")
        if (!tempDir.exists() && !tempDir.mkdirs()) {
            fail("无法创建应用私有缓存目录")
            return
        }
        val configJson = try {
            val o = JSONObject(Ebcachetv.defaultConfigJSON())
            o.put("listen", "127.0.0.1:$port")
            o.put("upstream", upstream)
            val cache = o.optJSONObject("cache") ?: JSONObject().also { o.put("cache", it) }
            cache.put("mode", Prefs.mode(this))
            cache.put("capacity_mib", Prefs.capacityMib(this))
            cache.put("temp_dir", tempDir.absolutePath)
            // Optional EmbyBond co-scheduling. Pairing token comes from Android
            // Keystore-backed SecureStore and is passed only in-memory here.
            val fb = o.optJSONObject("feedback") ?: JSONObject().also { o.put("feedback", it) }
            fb.put("enabled", Prefs.feedbackEnabled(this))
            val pairingAddress = Prefs.pairingAddress(this)
            if (pairingAddress.isNotBlank()) {
                fb.put("pairing_address", pairingAddress)
            } else {
                fb.remove("pairing_address")
            }
            fb.put("device_id", Prefs.deviceId(this))
            val token = SecureStore.loadToken(this)
            if (token.isNotBlank()) {
                fb.put("token", token)
            } else {
                fb.remove("token")
            }
            o.toString()
        } catch (t: Throwable) {
            fail("生成配置失败：${safeMessage(t)}")
            return
        }
        try {
            Ebcachetv.start(configJson)
            started = true
            isRunning = true
            ServiceState.startError = null
            handler.removeCallbacks(ticker)
            handler.post(ticker)
            updateNotification()
        } catch (t: Throwable) {
            fail(safeMessage(t))
        }
    }

    private fun safeMessage(t: Throwable): String {
        val m = t.message?.trim().orEmpty()
        return when {
            m.contains("listen failed", ignoreCase = true) ->
                "本地端口监听失败，请检查端口是否被占用"
            m.contains("upstream is required", ignoreCase = true) ->
                "请先在设置中填写上游服务器地址"
            m.isBlank() -> "启动失败"
            else -> m.take(160)
        }
    }

    private fun fail(message: String) {
        started = false
        isRunning = false
        ServiceState.startError = message
        Prefs.setServiceEnabled(this, false)
        handler.removeCallbacks(ticker)
        try {
            getSystemService(NotificationManager::class.java)
                .notify(NOTIFICATION_ID, buildNotification("启动失败：$message"))
        } catch (_: Throwable) {
        }
        handler.postDelayed({
            if (!started) {
                stopForegroundCompat()
                stopSelf()
            }
        }, 1200L)
    }

    private fun updateNotification() {
        if (!started) return
        val status = try {
            StatusData.parse(Ebcachetv.statusJSON())
        } catch (_: Throwable) {
            StatusData()
        }
        val text = buildString {
            append("127.0.0.1:")
            append(Prefs.port(this@EbCacheService))
            append(" · 缓存 ")
            append(UiFormat.bytes(status.cacheUsedBytes))
            append(" / ")
            append(UiFormat.bytes(status.cacheCapacityBytes))
            append(" · 下载 ")
            append(UiFormat.mbps(status.upstreamMbps))
        }
        try {
            getSystemService(NotificationManager::class.java)
                .notify(NOTIFICATION_ID, buildNotification(text))
        } catch (_: Throwable) {
        }
    }

    private fun stopProxy() {
        handler.removeCallbacks(ticker)
        if (started || isRunning) {
            try {
                Ebcachetv.stop()
            } catch (_: Throwable) {
            }
        }
        started = false
        isRunning = false
    }

    override fun onDestroy() {
        stopProxy()
        stopForegroundCompat()
        super.onDestroy()
    }
}