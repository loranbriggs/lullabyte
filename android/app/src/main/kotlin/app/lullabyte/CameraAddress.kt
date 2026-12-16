package app.lullabyte

import java.net.URI

/** Turns what the user typed into the camera's WHEP URL (the same one the monitor Pi plays). */
object CameraAddress {
    const val DEFAULT = "lullabyte-camera.local"
    private const val PORT = 8889

    /** [input] is a host name or IP address, with an optional port. Returns null if it's neither. */
    fun whepUrl(input: String): String? {
        val bare = input.trim().removePrefix("http://").substringBefore('/')
        val uri = runCatching { URI("http://$bare") }.getOrNull() ?: return null
        val host = uri.host ?: return null
        if (uri.userInfo != null) return null
        val port = if (uri.port > 0) uri.port else PORT
        return "http://$host:$port/nursery/whep"
    }
}
