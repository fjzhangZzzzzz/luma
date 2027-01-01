package io.github.luma

import android.os.SystemClock
import android.util.Log
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.analytics.AnalyticsListener

// Fixed messages only. Never pass media metadata, URLs, headers or exception text.
internal object PlaybackChecks {
    private const val TAG = "LumaCheck"

    fun poster(ok: Boolean) { Log.i(TAG, "poster=$ok") }
    fun saved(position: Long) { Log.i(TAG, "progressSavedMs=$position") }

    fun watch(player: ExoPlayer, position: Long, timings: StreamTimings) {
        if (position > 0) Log.i(TAG, "resumeMs=$position")
        val started = SystemClock.elapsedRealtime()
        player.addAnalyticsListener(object : AnalyticsListener {
            private var audible = false

            override fun onAudioPositionAdvancing(eventTime: AnalyticsListener.EventTime, playoutStartSystemTimeMs: Long) {
                if (!audible) Log.i(TAG, "audioStarted=true")
                audible = true
            }
        })
        player.addListener(object : Player.Listener {
            private var first = true
            private var seeking = false

            override fun onRenderedFirstFrame() {
                if (!first) return
                first = false
                Log.i(TAG, "firstFrameMs=${SystemClock.elapsedRealtime() - started}")
                Log.i(TAG, "firstFrameSeekable=${player.isCurrentMediaItemSeekable}")
                Log.i(TAG, "firstFrameRequests=${timings.requests}")
            }

            override fun onPositionDiscontinuity(oldPosition: Player.PositionInfo, newPosition: Player.PositionInfo, reason: Int) {
                if (reason == Player.DISCONTINUITY_REASON_SEEK) seeking = true
            }

            override fun onEvents(player: Player, events: Player.Events) {
                if (seeking && player.playbackState == Player.STATE_READY && player.playerError == null) {
                    seeking = false
                    Log.i(TAG, "seekCompleteMs=${player.currentPosition}")
                }
            }

            override fun onPlayerError(error: PlaybackException) {
                Log.i(TAG, "playerError=${error.errorCode}")
            }
        })
    }
}

// One instance per playback. A reopened HTTP range counts as another request.
internal class StreamTimings {
    @Volatile var requests = 0
        private set
    private var started = 0L
    private var headers = false
    private var received = false

    @Synchronized fun start() {
        if (requests++ == 0) started = SystemClock.elapsedRealtime()
        Log.i("LumaCheck", "requestCount=$requests")
    }

    @Synchronized fun response() {
        if (headers) return
        headers = true
        Log.i("LumaCheck", "firstHttpMs=${SystemClock.elapsedRealtime() - started}")
    }

    @Synchronized fun firstByte() {
        if (received) return
        received = true
        Log.i("LumaCheck", "firstByteMs=${SystemClock.elapsedRealtime() - started}")
    }
}
