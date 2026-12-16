package app.lullabyte

import java.io.ByteArrayOutputStream
import java.io.IOException
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.net.SocketTimeoutException

/**
 * Looks up a .local name. Android only does this itself since about version 12. The query goes out
 * from an ordinary port, so the camera answers us directly and no multicast lock is needed.
 */
object Mdns {
    private const val TYPE_A = 1

    fun lookup(host: String): InetAddress? {
        val query = query(host)
        DatagramSocket().use { socket ->
            socket.soTimeout = 700
            repeat(3) {
                try {
                    socket.send(DatagramPacket(query, query.size, InetAddress.getByName("224.0.0.251"), 5353))
                    val reply = DatagramPacket(ByteArray(1500), 1500)
                    socket.receive(reply)
                    parse(reply.data.copyOf(reply.length), host)?.let { return it }
                } catch (_: SocketTimeoutException) {
                    // ask again
                } catch (_: IOException) {
                    return null // no network
                }
            }
        }
        return null
    }

    fun query(host: String): ByteArray {
        val out = ByteArrayOutputStream()
        out.write(byteArrayOf(0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0)) // one question
        for (label in host.trimEnd('.').split('.')) {
            val bytes = label.toByteArray()
            out.write(bytes.size)
            out.write(bytes)
        }
        out.write(byteArrayOf(0, 0, TYPE_A.toByte(), 0, 1))
        return out.toByteArray()
    }

    /** Returns the IPv4 address for [host] in a DNS reply, or null if it has none or is malformed. */
    fun parse(msg: ByteArray, host: String): InetAddress? = try {
        var pos = 12
        repeat(u16(msg, 4)) { pos = name(msg, pos).second + 4 }
        var found: InetAddress? = null
        for (i in 0 until u16(msg, 6)) {
            val (name, end) = name(msg, pos)
            val type = u16(msg, end)
            val length = u16(msg, end + 8)
            val data = end + 10
            if (type == TYPE_A && length == 4 && name.equals(host.trimEnd('.'), ignoreCase = true)) {
                found = InetAddress.getByAddress(msg.copyOfRange(data, data + 4))
                break
            }
            pos = data + length
        }
        found
    } catch (_: IndexOutOfBoundsException) {
        null
    }

    private fun u8(msg: ByteArray, at: Int) = msg[at].toInt() and 0xff
    private fun u16(msg: ByteArray, at: Int) = (u8(msg, at) shl 8) or u8(msg, at + 1)

    /** Reads a possibly compressed name; returns it and the position just after it. */
    private fun name(msg: ByteArray, start: Int): Pair<String, Int> {
        val labels = mutableListOf<String>()
        var pos = start
        var end = -1
        var jumps = 0
        while (true) {
            val length = u8(msg, pos)
            when {
                length == 0 -> return labels.joinToString(".") to (if (end >= 0) end else pos + 1)
                length >= 0xc0 -> {
                    if (end < 0) end = pos + 2
                    if (++jumps > 16) throw IndexOutOfBoundsException("pointer loop")
                    pos = u16(msg, pos) and 0x3fff
                }
                else -> {
                    if (pos + 1 + length > msg.size) throw IndexOutOfBoundsException("label")
                    labels += String(msg, pos + 1, length)
                    pos += 1 + length
                }
            }
        }
    }
}
