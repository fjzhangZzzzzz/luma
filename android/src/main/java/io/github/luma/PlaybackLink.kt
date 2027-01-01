package io.github.luma

// Confined to the main looper. Only an established playback session uses this
// check: during pairing a 401 from the same endpoint still means pending.
internal class PlaybackLink(
    private val schedule: (Runnable, Long) -> Unit,
    private val cancel: (Runnable) -> Unit,
    private val probe: ((Int?) -> Unit) -> Unit,
    private val revoked: () -> Unit
) {
    private var session: Runnable? = null
    private var busy = false

    fun start() {
        if (session != null) return
        val tick = object : Runnable {
            override fun run() {
                if (session !== this || busy) return
                busy = true
                probe { status ->
                    busy = false
                    if (session !== this) {
                        // A resume or version switch waited for the old request.
                        session?.run()
                    } else if (status == 401) {
                        stop()
                        revoked()
                    } else {
                        schedule(this, 10_000L)
                    }
                }
            }
        }
        session = tick
        tick.run()
    }

    fun stop() {
        session?.let(cancel)
        session = null
    }
}
