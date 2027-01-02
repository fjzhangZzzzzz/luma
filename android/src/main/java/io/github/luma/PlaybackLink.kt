package io.github.luma

// 仅在主线程中检查已建立的播放会话。
// 配对期间同一端点返回 401 仍表示等待中。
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
                        // 续播或切换版本时已等待旧请求结束。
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
