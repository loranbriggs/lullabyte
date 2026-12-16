package app.lullabyte

enum class Status { CONNECTING, LIVE, RECONNECTING, NO_SIGNAL }

/**
 * Decides what to tell the user, from playback counters alone: a frozen picture looks the same as a
 * live one, so connection state isn't enough. Port of the logic in web/app.js; keep them in step.
 *
 * Only an increase counts as progress, because a reconnect resets the counters to zero. Audio uses
 * packet counts, never totalSamplesReceived, which also counts concealment samples.
 */
class StreamHealth(now: Long) {
    private var frames = 0L
    private var audioPackets = 0L
    private var frameAt = now
    private var audioAt = now
    private var everFlowed = false

    /** Records a sample. Returns true if the stream made progress. */
    fun sample(framesDecoded: Long, audioPacketsReceived: Long, now: Long): Boolean {
        val video = framesDecoded > frames
        val audio = audioPacketsReceived > audioPackets
        if (video) frameAt = now
        if (audio) audioAt = now
        if (video) everFlowed = true
        frames = framesDecoded
        audioPackets = audioPacketsReceived
        return video || audio
    }

    /**
     * While the picture is hidden (screen off), Android may take the video decoder away. Sound is
     * what matters then, so either one counts and the sound isn't interrupted to fix the picture.
     */
    private fun staleMs(now: Long, pictureVisible: Boolean) =
        now - if (pictureVisible) frameAt else maxOf(frameAt, audioAt)

    fun status(now: Long, pictureVisible: Boolean): Status {
        val stale = staleMs(now, pictureVisible)
        return when {
            stale > NO_SIGNAL_MS -> Status.NO_SIGNAL
            !everFlowed -> Status.CONNECTING
            stale < RECONNECTING_MS -> Status.LIVE
            else -> Status.RECONNECTING
        }
    }

    /** Picture but no sound, for example with the microphone unplugged. */
    fun soundMissing(now: Long, pictureVisible: Boolean) =
        status(now, pictureVisible) == Status.LIVE && now - audioAt > NO_SIGNAL_MS

    /** Each new connection gets time to start before it's judged. */
    fun shouldReconnect(now: Long, connectStartedAt: Long, pictureVisible: Boolean) =
        staleMs(now, pictureVisible) > STALE_RECONNECT_MS && now - connectStartedAt > STALE_RECONNECT_MS

    companion object {
        const val RECONNECTING_MS = 3_000L
        const val STALE_RECONNECT_MS = 5_000L
        const val NO_SIGNAL_MS = 10_000L
    }
}
