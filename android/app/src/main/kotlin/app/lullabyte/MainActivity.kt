package app.lullabyte

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.app.PictureInPictureParams
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.graphics.Rect
import android.graphics.drawable.GradientDrawable
import android.media.AudioManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.text.InputType
import android.util.Log
import android.util.Rational
import android.view.View
import android.view.WindowInsets
import android.view.WindowInsetsController
import android.view.WindowManager
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import org.webrtc.RendererCommon
import org.webrtc.SurfaceViewRenderer

/**
 * The monitor screen: picture, status, sound meter and volume, like the bedside monitor. Leaving it
 * shrinks it to picture-in-picture. The stream itself belongs to [MonitorService].
 */
class MainActivity : Activity() {
    private val main = Handler(Looper.getMainLooper())
    private lateinit var audio: AudioManager
    private lateinit var rtc: Rtc

    private lateinit var root: LinearLayout
    private lateinit var left: LinearLayout
    private lateinit var right: LinearLayout
    private lateinit var stage: View
    private lateinit var video: SurfaceViewRenderer
    private lateinit var scrim: View
    private lateinit var banner: TextView
    private lateinit var status: TextView
    private lateinit var dot: GradientDrawable
    private lateinit var meter: LevelMeter
    private lateinit var volume: TextView

    private var service: MonitorService? = null
    private var bound = false
    private var videoAspect = Rational(4, 3)

    private val connection = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName, binder: IBinder) {
            service = (binder as MonitorService.LocalBinder).service.also {
                it.onUpdate = ::render
                it.onStopped = ::finishAndRemoveTask
                it.client.output = video
                it.client.pictureVisible = true
            }
            render()
        }

        override fun onServiceDisconnected(name: ComponentName) {
            service = null
        }
    }

    private val meterTick = object : Runnable {
        override fun run() {
            meter.setPeak(rtc.takePeak())
            renderVolume()
            main.postDelayed(this, 50)
        }
    }

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        audio = getSystemService(AudioManager::class.java)
        volumeControlStream = AudioManager.STREAM_MUSIC
        rtc = Rtc.get(this)

        setContentView(R.layout.main)
        root = findViewById(R.id.root)
        left = findViewById(R.id.left)
        right = findViewById(R.id.right)
        stage = findViewById(R.id.stage)
        video = findViewById(R.id.video)
        scrim = findViewById(R.id.scrim)
        banner = findViewById(R.id.banner)
        status = findViewById(R.id.status)
        dot = findViewById<View>(R.id.dot).background.mutate() as GradientDrawable
        meter = findViewById(R.id.meter)
        volume = findViewById(R.id.volume)

        video.init(rtc.egl.eglBaseContext, object : RendererCommon.RendererEvents {
            override fun onFirstFrameRendered() = Unit
            override fun onFrameResolutionChanged(w: Int, h: Int, rotation: Int) {
                if (w <= 0 || h <= 0) return
                runOnUiThread {
                    val (pw, ph) = if (rotation % 180 == 0) w to h else h to w
                    // Android rejects picture-in-picture windows narrower or wider than this.
                    videoAspect = when {
                        pw * 100 > ph * 239 -> Rational(239, 100)
                        ph * 100 > pw * 239 -> Rational(100, 239)
                        else -> Rational(pw, ph)
                    }
                    updatePip()
                }
            }
        })
        video.setScalingType(RendererCommon.ScalingType.SCALE_ASPECT_FIT)
        video.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> updatePip() }

        findViewById<View>(R.id.volume_up).setOnClickListener { step(AudioManager.ADJUST_RAISE) }
        findViewById<View>(R.id.volume_down).setOnClickListener { step(AudioManager.ADJUST_LOWER) }
        findViewById<View>(R.id.settings).setOnClickListener { showSettings() }

        if (Build.VERSION.SDK_INT >= 28) {
            window.attributes = window.attributes.apply {
                layoutInDisplayCutoutMode = if (Build.VERSION.SDK_INT >= 30) {
                    WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_ALWAYS
                } else {
                    WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
                }
            }
            root.setOnApplyWindowInsetsListener { view, insets ->
                val c = insets.displayCutout
                if (pip()) view.setPadding(0, 0, 0, 0)
                else view.setPadding(c?.safeInsetLeft ?: 0, c?.safeInsetTop ?: 0, c?.safeInsetRight ?: 0, c?.safeInsetBottom ?: 0)
                insets
            }
        }
        arrange()

        if (Build.VERSION.SDK_INT >= 33 &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            // Monitoring works without it; only the notification would be hidden.
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), 0)
        }
    }

    override fun onStart() {
        super.onStart()
        MonitorService.start(this)
        bound = bindService(Intent(this, MonitorService::class.java), connection, Context.BIND_AUTO_CREATE)
        main.post(meterTick)
    }

    /** Not called in picture-in-picture, only when nothing of us is visible. */
    override fun onStop() {
        main.removeCallbacks(meterTick)
        service?.let {
            it.onUpdate = null
            it.onStopped = null
            it.client.output = null
            it.client.pictureVisible = false
        }
        service = null
        if (bound) unbindService(connection)
        bound = false
        super.onStop()
    }

    override fun onDestroy() {
        video.release()
        super.onDestroy()
    }

    // ---- Layout ----

    override fun onConfigurationChanged(config: Configuration) {
        super.onConfigurationChanged(config)
        arrange()
    }

    override fun onWindowFocusChanged(focused: Boolean) {
        super.onWindowFocusChanged(focused)
        if (focused) hideSystemBars()
    }

    private fun hideSystemBars() {
        if (Build.VERSION.SDK_INT >= 30) {
            window.setDecorFitsSystemWindows(false)
            window.insetsController?.apply {
                systemBarsBehavior = WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
                hide(WindowInsets.Type.systemBars())
            }
        } else {
            @Suppress("DEPRECATION")
            window.decorView.systemUiVisibility = View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY or
                View.SYSTEM_UI_FLAG_FULLSCREEN or View.SYSTEM_UI_FLAG_HIDE_NAVIGATION or
                View.SYSTEM_UI_FLAG_LAYOUT_STABLE or View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN or
                View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION
        }
    }

    /** Landscape: a bar on each side of the picture. Portrait: above and below. Small window: none. */
    private fun arrange() {
        val small = pip()
        val portrait = resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT
        left.visibility = if (small) View.GONE else View.VISIBLE
        right.visibility = left.visibility
        // In a small window the screen may sleep; the sound carries on.
        if (small) window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        else window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        root.requestApplyInsets()

        val match = LinearLayout.LayoutParams.MATCH_PARENT
        val bar = dp(88)
        val along = if (portrait) LinearLayout.HORIZONTAL else LinearLayout.VERTICAL
        root.orientation = if (portrait) LinearLayout.VERTICAL else LinearLayout.HORIZONTAL
        for (gutter in listOf(left, right)) {
            gutter.orientation = along
            gutter.layoutParams = if (portrait) LinearLayout.LayoutParams(match, bar) else LinearLayout.LayoutParams(bar, match)
        }
        stage.layoutParams = if (portrait) LinearLayout.LayoutParams(match, 0, 1f) else LinearLayout.LayoutParams(0, match, 1f)
        findViewById<View>(R.id.spacer).layoutParams = LinearLayout.LayoutParams(0, 0, 1f)
        meter.layoutParams = (if (portrait) LinearLayout.LayoutParams(0, dp(16), 1f) else LinearLayout.LayoutParams(dp(16), 0, 1f))
            .apply { setMargins(dp(10), dp(10), dp(10), dp(10)) }

        // Louder is up, or to the right.
        val up = findViewById<View>(R.id.volume_up) ?: return
        val down = findViewById<View>(R.id.volume_down)
        val box = findViewById<View>(R.id.volume_box)
        val order = if (portrait) listOf(down, box, up) else listOf(up, box, down)
        order.forEach(right::removeView)
        order.forEach(right::addView)
    }

    // ---- Picture-in-picture ----

    private fun pip() = isInPictureInPictureMode

    private fun pipParams(): PictureInPictureParams {
        val builder = PictureInPictureParams.Builder().setAspectRatio(videoAspect)
        val rect = Rect()
        if (!pip() && video.getGlobalVisibleRect(rect)) builder.setSourceRectHint(rect)
        if (Build.VERSION.SDK_INT >= 31) builder.setAutoEnterEnabled(true)
        return builder.build()
    }

    private fun updatePip() {
        if (!packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)) return
        runCatching { setPictureInPictureParams(pipParams()) }.onFailure { Log.w("Lullabyte", "pip", it) }
    }

    /** False if the device lacks it or the user turned it off. Sound goes on in the background either way. */
    private fun enterPip(): Boolean =
        packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE) &&
            runCatching { enterPictureInPictureMode(pipParams()) }.getOrDefault(false)

    // Android 12 and newer enter by themselves (setAutoEnterEnabled), with a smoother animation.
    override fun onUserLeaveHint() {
        super.onUserLeaveHint()
        if (Build.VERSION.SDK_INT < 31) enterPip()
    }

    @Deprecated("Deprecated in Java")
    override fun onBackPressed() {
        if (!enterPip()) moveTaskToBack(true)
    }

    override fun onPictureInPictureModeChanged(inPip: Boolean, config: Configuration) {
        super.onPictureInPictureModeChanged(inPip, config)
        arrange()
        render()
    }

    // ---- Rendering ----

    private fun render() {
        val client = service?.client ?: return
        val (label, color) = when (client.status) {
            Status.LIVE -> R.string.live to R.color.dot_live
            Status.CONNECTING -> R.string.connecting to R.color.dot_wait
            Status.RECONNECTING -> R.string.reconnecting to R.color.dot_wait
            Status.NO_SIGNAL -> R.string.no_signal to R.color.dot_bad
        }
        status.setText(label)
        dot.setColor(getColor(color))
        // A frozen picture must never pass for a quiet nursery.
        scrim.visibility = if (client.status == Status.LIVE) View.GONE else View.VISIBLE

        val warning = when {
            client.soundMissing -> R.string.no_sound
            client.status == Status.NO_SIGNAL -> R.string.no_signal_from_camera
            client.status != Status.LIVE && pip() -> label // the status is hidden in the small window
            else -> null
        }
        banner.visibility = if (warning == null) View.GONE else View.VISIBLE
        if (warning != null) banner.setText(warning)
        banner.textSize = if (pip()) 12f else 18f
        (banner.layoutParams as FrameLayout.LayoutParams).topMargin = if (pip()) 0 else dp(12)
    }

    private fun renderVolume() {
        val now = audio.getStreamVolume(AudioManager.STREAM_MUSIC)
        val text = if (now == 0) getString(R.string.muted)
        else "${now * 100 / audio.getStreamMaxVolume(AudioManager.STREAM_MUSIC)}%"
        if (volume.text.toString() != text) volume.text = text
    }

    private fun step(direction: Int) {
        // Do Not Disturb can forbid unmuting.
        runCatching { audio.adjustStreamVolume(AudioManager.STREAM_MUSIC, direction, 0) }
        renderVolume()
    }

    private fun showSettings() {
        val input = EditText(this).apply {
            setText(Prefs.camera(this@MainActivity))
            hint = CameraAddress.DEFAULT
            setSingleLine()
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            selectAll()
        }
        val box = FrameLayout(this).apply {
            setPadding(dp(20), dp(8), dp(20), 0)
            addView(input)
        }
        val dialog = AlertDialog.Builder(this)
            .setTitle(R.string.camera_address)
            .setMessage(R.string.camera_address_help)
            .setView(box)
            .setPositiveButton(R.string.save, null)
            .setNegativeButton(android.R.string.cancel, null)
            .show()
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener {
            val address = input.text.toString().trim().ifEmpty { CameraAddress.DEFAULT }
            if (CameraAddress.whepUrl(address) == null) {
                input.error = getString(R.string.bad_address)
                return@setOnClickListener
            }
            Prefs.setCamera(this, address)
            service?.play()
            dialog.dismiss()
        }
    }

    private fun dp(n: Int) = (n * resources.displayMetrics.density).toInt()
}
