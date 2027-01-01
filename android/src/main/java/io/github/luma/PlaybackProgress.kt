package io.github.luma

import org.json.JSONObject

internal data class PlaybackProgress(val seconds: Double, val duration: Double, val updated: Long) {
    val positionMs: Long get() = (seconds * 1000).toLong()

    fun mergeInto(state: JSONObject): Boolean {
        if (state.optDouble("t") == seconds && state.optDouble("d") == duration &&
            state.optLong("at") == updated) return false
        state.put("t", seconds).put("d", duration).put("at", updated)
        return true
    }

    companion object {
        fun read(row: JSONObject): PlaybackProgress {
            val time = row.getDouble("t")
            val duration = row.getDouble("d")
            val updated = row.getLong("at")
            require(time.isFinite() && duration.isFinite() && time >= 0 && duration >= 0 && updated >= 0)
            require(time <= 604800 && duration <= 604800)
            // A completed file or a deliberate reset on another device starts at zero.
            return PlaybackProgress(if (duration > 0 && time >= duration) 0.0 else time, duration, updated)
        }
    }
}

// Only the newest request on the current screen may update the list or start a player.
internal class ProgressRequests {
    @Volatile private var generation = 0L
    fun next(): Long = ++generation
    fun cancel() { generation++ }
    fun current(request: Long) = request == generation
}

// Runs on the player looper. Pause, completion and exit still flush on the same FIFO worker.
internal class PlaybackCheckpoints(
    private val schedule: (Runnable, Long) -> Unit,
    private val cancel: (Runnable) -> Unit,
    private val active: () -> Boolean,
    private val write: () -> Unit
) {
    private var pending: Runnable? = null

    fun stop() {
        pending?.let(cancel)
        pending = null
    }

    fun update() {
        if (!active()) return stop()
        if (pending != null) return
        val tick = object : Runnable {
            override fun run() {
                if (pending !== this) return
                pending = null
                if (!active()) return
                write()
                update()
            }
        }
        pending = tick
        schedule(tick, 20_000L)
    }
}
