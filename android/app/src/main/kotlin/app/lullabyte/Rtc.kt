package app.lullabyte

import android.content.Context
import android.media.AudioAttributes
import android.util.Log
import org.webrtc.DefaultVideoDecoderFactory
import org.webrtc.EglBase
import org.webrtc.PeerConnectionFactory
import org.webrtc.audio.JavaAudioDeviceModule
import kotlin.math.abs

/** The WebRTC engine: one per process, kept for its lifetime. */
class Rtc private constructor(context: Context) {
    val egl: EglBase = EglBase.create()
    val factory: PeerConnectionFactory

    /** Called on a WebRTC thread when sound output breaks. */
    @Volatile var onAudioError: (() -> Unit)? = null

    private val peakLock = Any()
    private var peak = 0

    init {
        PeerConnectionFactory.initialize(
            PeerConnectionFactory.InitializationOptions.builder(context).createInitializationOptions(),
        )
        val audio = JavaAudioDeviceModule.builder(context)
            // Media, not the default voice call: the loudspeaker and the normal volume keys.
            .setAudioAttributes(
                AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                    .build(),
            )
            .setPlaybackSamplesReadyCallback { measure(it.data) }
            .setAudioTrackErrorCallback(object : JavaAudioDeviceModule.AudioTrackErrorCallback {
                override fun onWebRtcAudioTrackInitError(message: String?) = failed(message)
                override fun onWebRtcAudioTrackStartError(
                    code: JavaAudioDeviceModule.AudioTrackStartErrorCode?,
                    message: String?,
                ) = failed(message)
                override fun onWebRtcAudioTrackError(message: String?) = failed(message)
            })
            .createAudioDeviceModule()
        factory = PeerConnectionFactory.builder()
            .setAudioDeviceModule(audio)
            .setVideoDecoderFactory(DefaultVideoDecoderFactory(egl.eglBaseContext))
            .createPeerConnectionFactory()
        audio.release() // the factory holds its own reference
    }

    private fun failed(message: String?) {
        Log.e("Lullabyte", "audio output: $message")
        onAudioError?.invoke()
    }

    /** [pcm] is 16-bit little-endian, before the device volume, so the meter works with the volume down. */
    private fun measure(pcm: ByteArray) {
        var max = 0
        for (i in 0 until pcm.size - 1 step 2) {
            max = maxOf(max, abs((pcm[i + 1].toInt() shl 8) or (pcm[i].toInt() and 0xff)))
        }
        synchronized(peakLock) { peak = maxOf(peak, max) }
    }

    /** Loudest sample since the last call, 0 to 1. */
    fun takePeak(): Float = synchronized(peakLock) { peak.also { peak = 0 } } / 32768f

    companion object {
        private var instance: Rtc? = null

        /** Main thread only. */
        fun get(context: Context): Rtc = instance ?: Rtc(context.applicationContext).also { instance = it }
    }
}
