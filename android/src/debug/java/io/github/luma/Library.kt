package io.github.luma

import android.app.Activity
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.View
import android.widget.*
import androidx.media3.common.MediaItem
import androidx.media3.common.Player
import androidx.media3.datasource.DefaultHttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.ui.PlayerView
import org.json.JSONArray
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL
import java.util.concurrent.Executors

class Library : Activity() {
    private val base = "http://127.0.0.1:18097"
    private val worker = Executors.newSingleThreadExecutor()
    private val handler = Handler(Looper.getMainLooper())
    private var token = ""
    private var player: ExoPlayer? = null
    private var playing = ""
    private var resumePoint = 0L
    private var hasStarted = false
    private lateinit var list: LinearLayout
    private lateinit var note: TextView
    private lateinit var screen: PlayerView
    private lateinit var scroll: ScrollView
    @Volatile private var epoch = 0

    private fun request(path: String, body: JSONObject? = null): String {
        val c = URL(base + path).openConnection() as HttpURLConnection
        try {
            c.instanceFollowRedirects = false
            c.connectTimeout = 4000
            c.readTimeout = 6000
            if (path == "/api/v1/pair") {
                c.requestMethod = "POST"
                c.setRequestProperty("X-Luma-Pair", "start")
            } else c.setRequestProperty("Authorization", "Bearer $token")
            if (body != null) {
                c.doOutput = true
                c.setRequestProperty("Content-Type", "application/json")
                c.outputStream.use { it.write(body.toString().toByteArray()) }
            }
            if (c.responseCode == 401 && path.endsWith("/linked")) return "pending"
            check(c.responseCode in 200..299)
            return c.inputStream.bufferedReader().use { it.readText() }
        } finally { c.disconnect() }
    }

    private fun work(task: () -> Unit) {
        val ticket = epoch
        worker.execute {
            try { task() } catch (_: Exception) {
                runOnUiThread {
                    if (ticket == epoch && !isDestroyed) note.text = "连接或保存失败，请检查服务后重新连接"
                }
            }
        }
    }

    private fun button(label: String, click: () -> Unit) = Button(this).apply {
        text = label
        isAllCaps = false
        setOnClickListener { click() }
    }

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        note = TextView(this).apply { textSize = 20f }
        list = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        scroll = ScrollView(this).apply { addView(list) }
        screen = PlayerView(this).apply { visibility = View.GONE }
        setContentView(LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(0xff101620.toInt())
            setPadding(40, 60, 40, 44)
            addView(note)
            addView(scroll, LinearLayout.LayoutParams(-1, 0, 1f))
            addView(screen, LinearLayout.LayoutParams(-1, 0, 1f))
        })
        connect()
    }

    private fun connect() {
        val ticket = ++epoch
        list.removeAllViews()
        list.addView(button("重新连接") { connect() })
        note.text = "Luma · 正在连接"
        work {
            val response = JSONObject(request("/api/v1/pair"))
            if (ticket != epoch) return@work
            token = response.getString("token")
            runOnUiThread {
                if (ticket == epoch) note.text = "在电脑端 Luma 点击连接电视，输入  " + response.getString("code")
            }
            poll(ticket, 58)
        }
    }

    private fun poll(ticket: Int, left: Int) {
        handler.postDelayed({
            if (ticket != epoch || isDestroyed) return@postDelayed
            if (left == 0) { note.text = "配对码已过期，请重新连接"; return@postDelayed }
            work {
                if (request("/api/v1/linked") == "pending") poll(ticket, left - 1)
                else runOnUiThread { if (ticket == epoch) refresh() }
            }
        }, 2000)
    }

    private fun refresh() {
        val ticket = ++epoch
        note.text = "Luma · 媒体库"
        list.removeAllViews()
        list.addView(button("刷新媒体库") { refresh() })
        list.addView(button("重新配对") { connect() })
        work {
            val rows = JSONArray(request("/api/v1/library"))
            val states = JSONObject(request("/api/v1/state"))
            runOnUiThread {
                if (ticket != epoch || isDestroyed) return@runOnUiThread
                note.text = "Luma · 媒体库 · ${rows.length()} 部"
                for (i in 0 until rows.length()) {
                    val x = rows.getJSONObject(i)
                    val id = x.getString("id")
                    val s = states.optJSONObject(id) ?: continue
                    val title = x.optString("title", x.getString("name"))
                    val pos = s.optDouble("t", 0.0)
                    val fav = s.optBoolean("favorite")
                    val row = LinearLayout(this)
                    row.addView(button((if (pos > 0) "续播 ${pos.toInt()}s · " else "播放 · ") + title) {
                        play(id, title, (pos * 1000).toLong())
                    }, LinearLayout.LayoutParams(0, -2, 1f))
                    row.addView(button(if (fav) "★ 已收藏" else "☆ 收藏") {
                        row.getChildAt(1).isEnabled = false
                        work {
                            request("/api/v1/state", JSONObject().put("id", id).put("action", "favorite").put("favorite", !fav))
                            runOnUiThread { if (ticket == epoch && player == null) refresh() }
                        }
                    })
                    list.addView(row)
                }
            }
        }
    }

    private fun play(id: String, title: String, pos: Long) {
        if (!id.matches(Regex("[a-f0-9]{64}"))) return
        epoch++
        playing = id
        resumePoint = pos
        hasStarted = false
        note.text = title
        screen.visibility = View.VISIBLE
        scroll.visibility = View.GONE
        val http = DefaultHttpDataSource.Factory().setDefaultRequestProperties(mapOf("Authorization" to "Bearer $token"))
        val p = ExoPlayer.Builder(this).setMediaSourceFactory(DefaultMediaSourceFactory(http)).build()
        player = p
        screen.player = p
        screen.requestFocus()
        p.addListener(object : Player.Listener {
            override fun onPlayerError(error: androidx.media3.common.PlaybackException) {
                note.text = error.errorCodeName
            }
            override fun onPlaybackStateChanged(state: Int) {
                if (state == Player.STATE_READY && !p.isCurrentMediaItemSeekable && pos > 0) {
                    note.text = "此文件无法跳转，从头播放 · 已保留原进度"
                }
                if (state == Player.STATE_ENDED) save()
            }
            override fun onIsPlayingChanged(isPlaying: Boolean) {
                if (isPlaying) hasStarted = true
                if (!isPlaying && p.playbackState == Player.STATE_READY) save()
            }
        })
        p.setMediaItem(MediaItem.fromUri("$base/api/v1/media/$id"), pos)
        p.prepare()
        p.play()
    }

    private fun save() {
        val p = player ?: return
        if (!hasStarted || p.duration <= 0 || p.playerError != null) return
        if (!p.isCurrentMediaItemSeekable && p.currentPosition < resumePoint &&
            p.playbackState != Player.STATE_ENDED) return
        val t = if (p.playbackState == Player.STATE_ENDED) 0.0 else p.currentPosition / 1000.0
        val body = JSONObject().put("action", "progress").put("id", playing).put("t", t).put("d", p.duration / 1000.0)
        work { request("/api/v1/state", body) }
    }

    private fun closePlayer() {
        save()
        screen.player = null
        player?.release()
        player = null
        screen.visibility = View.GONE
        scroll.visibility = View.VISIBLE
    }

    @Deprecated("Activity back handling")
    override fun onBackPressed() {
        if (player == null) finish() else { closePlayer(); refresh() }
    }

    override fun onStop() {
        if (player != null) { closePlayer(); refresh() }
        super.onStop()
    }

    override fun onDestroy() {
        epoch++
        handler.removeCallbacksAndMessages(null)
        worker.shutdown()
        super.onDestroy()
    }
}
