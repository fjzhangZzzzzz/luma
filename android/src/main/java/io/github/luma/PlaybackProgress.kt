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
            // 已播完或在其他设备主动重置的文件从头播放。
            return PlaybackProgress(if (duration > 0 && time >= duration) 0.0 else time, duration, updated)
        }
    }
}

// 仅当前页面的最新请求可以更新列表或启动播放器。
internal class ProgressRequests {
    @Volatile private var generation = 0L
    fun next(): Long = ++generation
    fun cancel() { generation++ }
    fun current(request: Long) = request == generation
}

// 在播放器事件循环中运行。暂停、播完和退出仍由同一工作线程按顺序写入。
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
