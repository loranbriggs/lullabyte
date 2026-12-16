package app.lullabyte

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class CameraAddressTest {
    @Test fun defaultHost() =
        assertEquals("http://lullabyte-camera.local:8889/nursery/whep", CameraAddress.whepUrl(CameraAddress.DEFAULT))

    @Test fun acceptsIpPortAndPastedUrl() {
        assertEquals("http://192.168.1.50:8889/nursery/whep", CameraAddress.whepUrl(" 192.168.1.50 "))
        assertEquals("http://cam:9000/nursery/whep", CameraAddress.whepUrl("cam:9000"))
        assertEquals("http://cam.local:8889/nursery/whep", CameraAddress.whepUrl("http://cam.local:8889/nursery"))
    }

    @Test fun rejectsNonsense() {
        for (bad in listOf("", "   ", "two words", "user@host", "host:port")) assertNull(bad, CameraAddress.whepUrl(bad))
    }
}
