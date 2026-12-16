package app.lullabyte

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class StreamHealthTest {
    private val health = StreamHealth(0)

    @Test fun neverConnected() {
        assertEquals(Status.CONNECTING, health.status(1_000, true))
        assertEquals(Status.NO_SIGNAL, health.status(10_001, true))
    }

    @Test fun frozenPictureGoesStaleThenNoSignal() {
        health.sample(15, 50, 1_000)
        assertEquals(Status.LIVE, health.status(1_000, true))
        health.sample(15, 900, 4_000) // sound alone doesn't keep a visible picture live
        assertEquals(Status.RECONNECTING, health.status(4_000, true))
        assertEquals(Status.NO_SIGNAL, health.status(11_001, true))
    }

    @Test fun counterResetIsNotProgress() {
        health.sample(500, 500, 1_000)
        assertFalse(health.sample(0, 0, 5_000))
        assertEquals(Status.RECONNECTING, health.status(5_000, true))
        assertTrue(health.sample(10, 10, 6_000))
        assertEquals(Status.LIVE, health.status(6_000, true))
    }

    @Test fun hiddenPictureFollowsSound() {
        health.sample(15, 50, 1_000)
        health.sample(15, 1_000, 20_000)
        assertEquals(Status.LIVE, health.status(20_000, false))
        assertFalse(health.shouldReconnect(20_000, 0, false))
        assertTrue(health.shouldReconnect(20_000, 0, true))
        assertEquals(Status.NO_SIGNAL, health.status(30_001, false))
    }

    @Test fun missingSound() {
        health.sample(15, 50, 1_000)
        health.sample(200, 50, 11_000)
        assertFalse(health.soundMissing(11_000, true))
        health.sample(220, 50, 11_500)
        assertTrue(health.soundMissing(11_500, true))
        assertTrue(health.soundMissing(11_500, false))
        health.sample(235, 90, 12_500)
        assertFalse(health.soundMissing(12_500, true))
    }

    @Test fun newConnectionGetsTimeToStart() {
        assertFalse(health.shouldReconnect(60_000, 57_000, true))
        assertTrue(health.shouldReconnect(60_000, 54_000, true))
    }
}
