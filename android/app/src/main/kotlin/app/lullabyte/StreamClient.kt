package app.lullabyte

import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.util.Log
import org.webrtc.DataChannel
import org.webrtc.IceCandidate
import org.webrtc.MediaConstraints
import org.webrtc.MediaStream
import org.webrtc.MediaStreamTrack
import org.webrtc.PeerConnection
import org.webrtc.RtpTransceiver
import org.webrtc.SdpObserver
import org.webrtc.SessionDescription
import org.webrtc.VideoFrame
import org.webrtc.VideoSink
import org.webrtc.VideoTrack
import java.io.IOException
import java.net.HttpURLConnection
import java.net.InetAddress
import java.net.URL
import java.net.UnknownHostException
import java.util.concurrent.Executors

/**
 * Plays the camera over WHEP and reconnects forever. Port of web/app.js. Everything here runs on the
 * main thread; WebRTC and HTTP callbacks are posted back to it.
 */
class StreamClient(private val rtc: Rtc, private val onUpdate: () -> Unit) {
    private val main = Handler(Looper.getMainLooper())
    private val http = Executors.newCachedThreadPool()

    private var url: String? = null
    private var pc: PeerConnection? = null
    private var session: URL? = null // WHEP resource, for DELETE
    private var offerSent = false
    private var reconnectPending = false
    private var retryMs = MIN_RETRY_MS
    private var connectStartedAt = 0L
    private var health = StreamHealth(now())

    var status = Status.CONNECTING
        private set
    var soundMissing = false
        private set

    /** Whether someone can see the picture: full screen or picture-in-picture. */
    var pictureVisible = false
        set(value) {
            field = value
            if (url != null) update()
        }

    /** Where frames go. It outlives connections, so a reconnect doesn't need the activity. */
    @Volatile var output: VideoSink? = null
    private val sink = VideoSink { frame: VideoFrame -> output?.onFrame(frame) }

    private val reconnect = Runnable { connect() }
    private val ticker = object : Runnable {
        override fun run() {
            tick()
            main.postDelayed(this, TICK_MS)
        }
    }

    /** Starts playing [whepUrl], or does nothing if it's already playing. */
    fun start(whepUrl: String) {
        if (url == whepUrl) return
        stop()
        url = whepUrl
        health = StreamHealth(now())
        retryMs = MIN_RETRY_MS
        rtc.onAudioError = { main.post { if (url != null) scheduleReconnect("audio output failed") } }
        connect()
        main.postDelayed(ticker, TICK_MS)
        update()
    }

    fun stop() {
        url = null
        rtc.onAudioError = null
        main.removeCallbacks(ticker)
        main.removeCallbacks(reconnect)
        reconnectPending = false
        teardown()
    }

    private fun teardown() {
        val old = pc
        pc = null
        old?.dispose()
        session?.let(::delete)
        session = null
    }

    private fun scheduleReconnect(why: String) {
        if (reconnectPending) return
        Log.w(TAG, "reconnecting in $retryMs ms: $why")
        teardown()
        reconnectPending = true
        main.postDelayed(reconnect, retryMs)
        retryMs = minOf(retryMs * 2, MAX_RETRY_MS)
    }

    private fun connect() {
        reconnectPending = false
        teardown()
        val target = url ?: return
        connectStartedAt = now()
        offerSent = false

        lateinit var conn: PeerConnection
        fun onMain(block: () -> Unit) = main.post { if (pc === conn) block() }

        fun sendOffer() {
            if (offerSent) return
            offerSent = true
            val sdp = conn.localDescription?.description ?: return scheduleReconnect("no local description")
            http.execute {
                val result = runCatching { post(target, sdp) }
                main.post {
                    val answer = result.getOrNull()
                    if (pc !== conn) {
                        answer?.session?.let(::delete) // too late; don't leave it running on the camera
                    } else if (answer == null) {
                        scheduleReconnect(result.exceptionOrNull().toString())
                    } else {
                        session = answer.session
                        conn.setRemoteDescription(
                            Sdp(onFailure = { onMain { scheduleReconnect("answer: $it") } }),
                            SessionDescription(SessionDescription.Type.ANSWER, answer.sdp),
                        )
                    }
                }
            }
        }

        val config = PeerConnection.RTCConfiguration(emptyList()).apply {
            sdpSemantics = PeerConnection.SdpSemantics.UNIFIED_PLAN
        }
        conn = rtc.factory.createPeerConnection(config, object : PeerConnection.Observer {
            override fun onTrack(transceiver: RtpTransceiver) {
                onMain { (transceiver.receiver.track() as? VideoTrack)?.addSink(sink) }
            }
            override fun onConnectionChange(state: PeerConnection.PeerConnectionState) {
                when (state) {
                    PeerConnection.PeerConnectionState.FAILED,
                    PeerConnection.PeerConnectionState.CLOSED,
                    PeerConnection.PeerConnectionState.DISCONNECTED,
                    -> onMain { scheduleReconnect("connection $state") }
                    else -> Unit
                }
            }
            override fun onIceGatheringChange(state: PeerConnection.IceGatheringState) {
                if (state == PeerConnection.IceGatheringState.COMPLETE) onMain { sendOffer() }
            }
            override fun onSignalingChange(state: PeerConnection.SignalingState) = Unit
            override fun onIceConnectionChange(state: PeerConnection.IceConnectionState) = Unit
            override fun onIceConnectionReceivingChange(receiving: Boolean) = Unit
            override fun onIceCandidate(candidate: IceCandidate) = Unit
            override fun onIceCandidatesRemoved(candidates: Array<out IceCandidate>) = Unit
            override fun onAddStream(stream: MediaStream) = Unit
            override fun onRemoveStream(stream: MediaStream) = Unit
            override fun onDataChannel(channel: DataChannel) = Unit
            override fun onRenegotiationNeeded() = Unit
        }) ?: return scheduleReconnect("could not create a connection")
        pc = conn

        val receive = RtpTransceiver.RtpTransceiverInit(RtpTransceiver.RtpTransceiverDirection.RECV_ONLY)
        conn.addTransceiver(MediaStreamTrack.MediaType.MEDIA_TYPE_VIDEO, receive)
        conn.addTransceiver(MediaStreamTrack.MediaType.MEDIA_TYPE_AUDIO, receive)
        val failed = { why: String -> onMain { scheduleReconnect("offer: $why") }; Unit }
        conn.createOffer(Sdp(failed) { offer ->
            onMain {
                conn.setLocalDescription(Sdp(failed), offer)
                // LAN candidates arrive fast; don't wait forever for the rest.
                main.postDelayed({ if (pc === conn) sendOffer() }, GATHER_MS)
            }
        }, MediaConstraints())
    }

    private fun tick() {
        val conn = pc ?: return sample(0, 0)
        conn.getStats { report ->
            var frames = 0L
            var audio = 0L
            for (s in report.statsMap.values) {
                if (s.type != "inbound-rtp") continue
                when (s.members["kind"]) {
                    "video" -> frames = (s.members["framesDecoded"] as? Number)?.toLong() ?: 0
                    "audio" -> audio = (s.members["packetsReceived"] as? Number)?.toLong() ?: 0
                }
            }
            main.post { if (pc === conn) sample(frames, audio) }
        }
    }

    private fun sample(frames: Long, audioPackets: Long) {
        if (url == null) return
        if (health.sample(frames, audioPackets, now())) retryMs = MIN_RETRY_MS
        if (pc != null && health.shouldReconnect(now(), connectStartedAt, pictureVisible)) {
            scheduleReconnect("stream stalled")
        }
        update()
    }

    private fun update() {
        status = health.status(now(), pictureVisible)
        soundMissing = health.soundMissing(now(), pictureVisible)
        onUpdate()
    }

    private class Answer(val sdp: String, val session: URL?)

    private fun post(target: String, offer: String): Answer {
        val url = resolve(URL(target))
        val c = url.openConnection() as HttpURLConnection
        try {
            c.requestMethod = "POST"
            c.connectTimeout = 5_000
            c.readTimeout = 10_000
            c.doOutput = true
            c.setRequestProperty("Content-Type", "application/sdp")
            c.outputStream.use { it.write(offer.toByteArray()) }
            if (c.responseCode != 201) throw IOException("WHEP answered ${c.responseCode}")
            val session = c.getHeaderField("Location")?.let { URL(url, it) }
            return Answer(c.inputStream.use { it.readBytes().decodeToString() }, session)
        } finally {
            c.disconnect()
        }
    }

    private fun resolve(url: URL): URL = try {
        InetAddress.getByName(url.host)
        url
    } catch (e: UnknownHostException) {
        if (!url.host.endsWith(".local", ignoreCase = true)) throw e
        val address = Mdns.lookup(url.host) ?: throw e
        URL(url.protocol, address.hostAddress, url.port, url.file)
    }

    private fun delete(session: URL) {
        http.execute {
            runCatching {
                val c = session.openConnection() as HttpURLConnection
                c.requestMethod = "DELETE"
                c.connectTimeout = 3_000
                c.readTimeout = 3_000
                c.responseCode
                c.disconnect()
            }
        }
    }

    private class Sdp(
        private val onFailure: (String) -> Unit,
        private val onCreated: (SessionDescription) -> Unit = {},
    ) : SdpObserver {
        override fun onCreateSuccess(sdp: SessionDescription) = onCreated(sdp)
        override fun onSetSuccess() = Unit
        override fun onCreateFailure(error: String?) = onFailure(error.toString())
        override fun onSetFailure(error: String?) = onFailure(error.toString())
    }

    private companion object {
        const val TAG = "Lullabyte"
        const val TICK_MS = 1_000L
        const val GATHER_MS = 2_000L
        const val MIN_RETRY_MS = 1_000L
        const val MAX_RETRY_MS = 10_000L
        fun now() = SystemClock.elapsedRealtime()
    }
}
