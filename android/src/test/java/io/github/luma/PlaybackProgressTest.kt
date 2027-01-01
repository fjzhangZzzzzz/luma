package io.github.luma

import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test

class PlaybackProgressTest {
    private fun row(t: Double, d: Double = 90.0, at: Long = 2) =
        JSONObject().put("t", t).put("d", d).put("at", at)

    @Test fun updatesProgressOnlyIncludingBackwardSeekAndReset() {
        val state = row(60.0, at = 1).put("favorite", true).put("rating", "like").put("reason", "story")
        val next = PlaybackProgress.read(row(21.5))
        assertTrue(next.mergeInto(state))
        assertEquals(21500L, next.positionMs)
        assertEquals(2L, state.getLong("at"))
        assertFalse(next.mergeInto(state))
        assertTrue(PlaybackProgress.read(row(0.0, 0.0, 0)).mergeInto(state))
        assertEquals(0L, PlaybackProgress.read(state).positionMs)
        assertTrue(state.getBoolean("favorite"))
        assertEquals("like", state.getString("rating"))
        assertEquals("story", state.getString("reason"))
    }

    @Test fun completedFileStartsOverAndVersionsStaySeparate() {
        val states = JSONObject().put("a", row(90.0)).put("b", row(1.75))
        assertEquals(0L, PlaybackProgress.read(states.getJSONObject("a")).positionMs)
        assertEquals(1750L, PlaybackProgress.read(states.getJSONObject("b")).positionMs)
        assertEquals(0L, PlaybackProgress.read(row(95.0)).positionMs)
    }

    @Test fun invalidProgressDoesNotReplaceLastKnownState() {
        val state = row(40.0)
        for (invalid in listOf(JSONObject(), row(-1.0), row(1.0, -1.0), row(1.0, at = -1))) {
            assertThrows(Exception::class.java) { PlaybackProgress.read(invalid).mergeInto(state) }
            assertEquals(40.0, state.getDouble("t"), 0.0)
        }
    }

    @Test fun onlyNewestRequestCanApplyBeforePause() {
        val requests = ProgressRequests()
        val foreground = requests.next()
        val resume = requests.next()
        assertFalse(requests.current(foreground))
        assertTrue(requests.current(resume))
        requests.cancel()
        assertFalse(requests.current(resume))
        val afterReturn = requests.next()
        assertFalse(requests.current(resume))
        assertTrue(requests.current(afterReturn))
    }
}
