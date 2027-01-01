package io.github.luma

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.os.SystemClock
import android.widget.Button
import android.widget.LinearLayout
import android.widget.TextView
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.ui.PlayerView

class Probe : Activity() {
    private lateinit var screen: PlayerView
    private lateinit var report: TextView
    private var media: Uri? = null
    private var position = 0L

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        media = state?.getString("uri")?.let(Uri::parse)
        position = state?.getLong("position") ?: 0
        screen = PlayerView(this)
        report = TextView(this)
        val choose = Button(this).apply {
            text = "Luma · 选择本地视频"
            setOnClickListener {
                try {
                    startActivityForResult(Intent(Intent.ACTION_OPEN_DOCUMENT).apply {
                        type = "video/*"
                        addCategory(Intent.CATEGORY_OPENABLE)
                    }, 1)
                } catch (_: ActivityNotFoundException) {
                    report.text = "设备缺少系统文件选择器"
                }
            }
        }
        val sample = Button(this).apply {
            text = "播放测试样片 · 720p H.264 · 12 秒无声"
            setOnClickListener {
                val uri = Uri.parse("asset:///Luma-720p.mp4")
                media = uri
                position = 0
                play(uri)
            }
        }
        val cloud = Button(this).apply {
            text = "播放云端样片 · Luma"
            setOnClickListener {
                val uri = Uri.parse("http://127.0.0.1:18096/media/0")
                media = uri
                position = 0
                play(uri)
            }
        }
        setContentView(LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(32, 64, 32, 48)
            if (applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE != 0) addView(cloud)
            if (assets.list("")?.contains("Luma-720p.mp4") == true) addView(sample)
            addView(choose)
            addView(report)
            addView(screen, LinearLayout.LayoutParams(-1, 0, 1f))
        })
    }

    override fun onActivityResult(request: Int, result: Int, data: Intent?) {
        super.onActivityResult(request, result, data)
        if (request != 1 || result != RESULT_OK) return
        val uri = data?.data ?: return
        if (uri.scheme != "content") return
        media = uri
        position = 0
        play(uri)
    }

    private fun play(uri: Uri) {
        screen.player?.release()
        val start = SystemClock.elapsedRealtime()
        var first = true
        report.text = "准备播放…"
        val player = ExoPlayer.Builder(this).build()
        screen.player = player
        screen.requestFocus()
        player.addListener(object : Player.Listener {
            override fun onRenderedFirstFrame() {
                if (!first) return
                first = false
                if (uri.scheme == "http") android.util.Log.i("LumaProbe", "firstFrameMs=" + (SystemClock.elapsedRealtime() - start))
                val f = player.videoFormat
                report.text = "首帧 ${SystemClock.elapsedRealtime()-start} ms · ${f?.sampleMimeType} · ${f?.width}×${f?.height}"
            }
            override fun onPlayerError(error: PlaybackException) {
                if (uri.scheme == "http") android.util.Log.i("LumaProbe", error.errorCodeName)
                report.text = error.errorCodeName
            }
        })
        player.setMediaItem(MediaItem.fromUri(uri), position)
        player.prepare()
        player.play()
    }

    override fun onStart() {
        super.onStart()
        if (screen.player == null) media?.let(::play)
    }

    override fun onSaveInstanceState(out: Bundle) {
        out.putString("uri", media?.toString())
        out.putLong("position", screen.player?.currentPosition ?: position)
        super.onSaveInstanceState(out)
    }

    override fun onStop() {
        screen.player?.let {
            position = it.currentPosition
            screen.player = null
            it.release()
        }
        super.onStop()
    }
}
