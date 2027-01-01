package io.github.luma

import org.junit.Assert.*
import org.junit.Test

class PlaybackLinkTest {
    private val ticks = mutableListOf<Runnable>()
    private val requests = mutableListOf<(Int?) -> Unit>()
    private var revoked = 0
    private val monitor = PlaybackLink(
        schedule = { task, delay ->
            assertEquals(10_000L, delay)
            ticks.add(task)
        },
        cancel = { ticks.remove(it) },
        probe = { requests.add(it) },
        revoked = { revoked++ }
    )

    @Test fun checkImmediatelyAndOnlyRevokeOn401() {
        monitor.start()
        monitor.start()
        for (status in listOf(204, null, 503, 403)) {
            assertEquals(1, requests.size)
            requests.removeAt(0)(status)
            assertEquals(0, revoked)
            assertEquals(1, ticks.size)
            ticks.removeAt(0).run()
        }
        requests.removeAt(0)(401)
        assertEquals(1, revoked)
        assertTrue(ticks.isEmpty())
    }

    @Test fun staleCheckCannotRevokeNewPlaybackOrBuildUpRequests() {
        monitor.start()
        repeat(5) {
            monitor.stop()
            monitor.start()
        }
        assertEquals(1, requests.size)
        requests.removeAt(0)(401)
        assertEquals(0, revoked)
        assertEquals(1, requests.size)
        monitor.stop()
        requests.removeAt(0)(401)
        assertEquals(0, revoked)
        assertTrue(ticks.isEmpty())
        assertTrue(requests.isEmpty())
    }

    @Test fun backgroundCancelsTimerAndResumeChecksImmediately() {
        monitor.start()
        requests.removeAt(0)(204)
        val stale = ticks.single()
        monitor.stop()
        assertTrue(ticks.isEmpty())
        stale.run()
        assertTrue(requests.isEmpty())
        monitor.start()
        assertEquals(1, requests.size)
    }
}
