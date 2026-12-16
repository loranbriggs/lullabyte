package app.lullabyte

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.wifi.WifiManager
import android.os.Binder
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.util.Log

/**
 * Owns the stream, so sound carries on with the screen off or another app in front. Android requires
 * the ongoing notification for that. It shows the connection state, but never makes a sound: this
 * app has no alarm.
 */
class MonitorService : Service() {
    inner class LocalBinder : Binder() {
        val service get() = this@MonitorService
    }

    lateinit var client: StreamClient
        private set

    /** Set by the activity while it's on screen. */
    var onUpdate: (() -> Unit)? = null
    var onStopped: (() -> Unit)? = null

    private val notifications by lazy { getSystemService(NotificationManager::class.java) }
    private lateinit var wakeLock: PowerManager.WakeLock
    private lateinit var wifiLock: WifiManager.WifiLock
    private var foreground = false
    private var shownText = ""

    override fun onCreate() {
        super.onCreate()
        client = StreamClient(Rtc.get(this), ::update)
        notifications.createNotificationChannel(
            NotificationChannel(CHANNEL, getString(R.string.channel), NotificationManager.IMPORTANCE_LOW)
                .apply { setShowBadge(false) },
        )
        wakeLock = getSystemService(PowerManager::class.java)
            .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "lullabyte:stream")
            .apply { setReferenceCounted(false) }
        @Suppress("DEPRECATION") // the replacement mode only works with the screen on
        wifiLock = (applicationContext.getSystemService(Context.WIFI_SERVICE) as WifiManager)
            .createWifiLock(WifiManager.WIFI_MODE_FULL_HIGH_PERF, "lullabyte:stream")
            .apply { setReferenceCounted(false) }
    }

    override fun onBind(intent: Intent): IBinder = LocalBinder()

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            shutDown()
            onStopped?.invoke()
            return START_NOT_STICKY
        }
        shownText = statusText()
        try {
            if (Build.VERSION.SDK_INT >= 29) {
                startForeground(NOTIFICATION, notification(shownText), ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK)
            } else {
                startForeground(NOTIFICATION, notification(shownText))
            }
        } catch (e: IllegalStateException) {
            // Android restarted us in the background and won't allow it. Say so instead of going quiet.
            Log.e("Lullabyte", "cannot run in the background", e)
            shutDown()
            notifications.notify(NOTIFICATION, notification(getString(R.string.stopped_by_system), running = false))
            return START_NOT_STICKY
        }
        foreground = true
        @Suppress("WakelockTimeout") // held until the user presses Stop
        wakeLock.acquire()
        wifiLock.acquire()
        play()
        return START_STICKY
    }

    /** Plays the saved camera address; call again after changing it. */
    fun play() = client.start(CameraAddress.whepUrl(Prefs.camera(this)) ?: CameraAddress.whepUrl(CameraAddress.DEFAULT)!!)

    private fun shutDown() {
        client.stop()
        foreground = false
        if (wakeLock.isHeld) wakeLock.release()
        if (wifiLock.isHeld) wifiLock.release()
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onDestroy() {
        shutDown()
        super.onDestroy()
    }

    private fun update() {
        val text = statusText()
        if (foreground && text != shownText) {
            shownText = text
            notifications.notify(NOTIFICATION, notification(text))
        }
        onUpdate?.invoke()
    }

    private fun statusText() = getString(
        when {
            client.soundMissing -> R.string.no_sound
            client.status == Status.LIVE -> R.string.notification_live
            client.status == Status.NO_SIGNAL -> R.string.no_signal_from_camera
            client.status == Status.RECONNECTING -> R.string.reconnecting
            else -> R.string.connecting
        },
    )

    private fun notification(text: String, running: Boolean = true): Notification {
        val open = PendingIntent.getActivity(
            this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE,
        )
        val builder = Notification.Builder(this, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(getString(R.string.app_name))
            .setContentText(text)
            .setContentIntent(open)
            .setOngoing(running)
            .setAutoCancel(!running)
            .setShowWhen(false)
            .setOnlyAlertOnce(true)
            .setColor(getColor(R.color.accent))
            .setVisibility(Notification.VISIBILITY_PUBLIC)
            .setCategory(Notification.CATEGORY_SERVICE)
        if (running) {
            val stop = PendingIntent.getService(
                this, 1, Intent(this, MonitorService::class.java).setAction(ACTION_STOP), PendingIntent.FLAG_IMMUTABLE,
            )
            builder.addAction(Notification.Action.Builder(null, getString(R.string.stop), stop).build())
        }
        if (Build.VERSION.SDK_INT >= 31) builder.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
        return builder.build()
    }

    companion object {
        private const val ACTION_STOP = "app.lullabyte.STOP"
        private const val CHANNEL = "monitoring"
        private const val NOTIFICATION = 1

        fun start(context: Context) {
            context.startForegroundService(Intent(context, MonitorService::class.java))
        }
    }
}
