package app.lullabyte

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class MdnsTest {
    private val host = "lullabyte-camera.local"

    /** A reply as avahi sends it: the question echoed, then answers naming it by pointer. */
    private fun reply(vararg answers: ByteArray): ByteArray {
        val q = Mdns.query(host)
        q[2] = 0x84.toByte()
        q[7] = answers.size.toByte()
        return answers.fold(q) { all, a -> all + a }
    }

    private fun record(type: Int, data: ByteArray) =
        byteArrayOf(0xc0.toByte(), 12, 0, type.toByte(), 0, 1, 0, 0, 0, 10, 0, data.size.toByte()) + data

    private val a = record(1, byteArrayOf(192.toByte(), 168.toByte(), 1, 50))
    private val aaaa = record(28, ByteArray(16))

    @Test fun findsIpv4AfterOtherRecords() =
        assertEquals("192.168.1.50", Mdns.parse(reply(aaaa, a), host)?.hostAddress)

    @Test fun ignoresCaseAndOtherHosts() {
        assertEquals("192.168.1.50", Mdns.parse(reply(a), "Lullabyte-Camera.local")?.hostAddress)
        assertNull(Mdns.parse(reply(a), "other.local"))
    }

    @Test fun survivesMalformedReplies() {
        val good = reply(a)
        for (n in good.indices) assertNull(Mdns.parse(good.copyOf(n), host))
        val loop = reply(a).also { it[12] = 0xc0.toByte(); it[13] = 12 }
        assertNull(Mdns.parse(loop, host))
    }
}
