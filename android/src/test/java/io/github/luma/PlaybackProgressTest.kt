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

    @Test fun uninterruptedPlaybackKeepsLastCheckpointAfterFailure() {
        var now = 0L
        var playing = true
        val writes = mutableListOf<Long>()
        val tasks = mutableMapOf<Runnable, Long>()
        val timer = PlaybackCheckpoints(
            schedule = { task, delay -> tasks[task] = now + delay },
            cancel = { tasks.remove(it) },
            active = { playing },
            write = { writes.add(now) }
        )
        timer.update()
        timer.update()
        repeat(3) {
            val next = tasks.keys.single()
            now = tasks.remove(next)!!
            next.run()
        }
        now = 65_000L
        playing = false
        tasks.keys.single().also { tasks.remove(it) }.run()
        assertTrue(tasks.isEmpty())
        assertEquals(listOf(20_000L, 40_000L, 60_000L), writes)
    }

    @Test fun cancelledTickCannotOverwriteCompletionOrWriteToAnotherVersion() {
        var version = "a"
        val saved = mutableMapOf<String, Long>()
        val tasks = mutableListOf<Runnable>()
        val timer = PlaybackCheckpoints(
            schedule = { task, _ -> tasks.add(task) },
            cancel = { tasks.remove(it) },
            active = { true },
            write = { saved[version] = 20_000L }
        )
        timer.update()
        val stale = tasks.single()
        timer.stop()
        assertTrue(tasks.isEmpty())
        saved[version] = 0L
        stale.run()
        assertEquals(0L, saved.getValue(version))
        version = "b"
        timer.update()
        stale.run()
        assertFalse(saved.containsKey(version))
        tasks.removeAt(0).run()
        assertEquals(20_000L, saved.getValue(version))
        timer.stop()
        assertTrue(tasks.isEmpty())
    }
}
