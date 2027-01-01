package io.github.luma

import androidx.media3.exoplayer.ExoPlayer

@Suppress("UNUSED_PARAMETER")
internal object PlaybackChecks {
    fun poster(ok: Boolean) = Unit
    fun saved(position: Long) = Unit
    fun watch(player: ExoPlayer, position: Long, timings: StreamTimings) = Unit
}

internal class StreamTimings {
    fun start() = Unit
    fun response() = Unit
    fun firstByte() = Unit
}
