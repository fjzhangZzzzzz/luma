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
            if (applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE != 0 &&
                assets.list("").orEmpty().contains("fixture-url.txt")) {
                val testUri = Uri.parse(assets.open("fixture-url.txt").bufferedReader().use { it.readText().trim() })
                addView(Button(this@Probe).apply {
                    text = "局域网测试 · 4K"
                    setOnClickListener {
                        media = null
                        generation++
                        runCase(listOf("lan-4k"), 0, generation, testUri)
                    }
                })
            }
            val clips = assets.list("").orEmpty().filter { it.startsWith("probe-") && (it.endsWith(".mp4") || it == "probe-dual.mkv") }.sorted()
            if (clips.isNotEmpty()) addView(Button(this@Probe).apply {
                text = "连续测试 · 1080p / 4K · 有低音量测试音"
                setOnClickListener {
                    media = null
                    generation++
                    runCase(clips, 0, generation)
                }
            })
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

    private var generation = 0

    private fun runCase(files: List<String>, index: Int, token: Int, fixture: Uri? = null) {
        if (token != generation) return
        screen.player?.release()
        screen.player = null
        if (index == files.size) {
            report.text = "测试结束 · 共 $index 段"
            screen.useController = true
            return
        }
        screen.useController = false
        val file = files[index]
        val dual = file == "probe-dual.mkv"
        var initialAudio: String? = null
        report.text = "${index + 1}/${files.size} · $file"
        val renderers = object : androidx.media3.exoplayer.DefaultRenderersFactory(this) {
            override fun buildTextRenderers(
                context: android.content.Context,
                output: androidx.media3.exoplayer.text.TextOutput,
                outputLooper: android.os.Looper,
                extensionRendererMode: Int,
                out: ArrayList<androidx.media3.exoplayer.Renderer>
            ) {
                super.buildTextRenderers(context, output, outputLooper, extensionRendererMode, out)
                out.filterIsInstance<androidx.media3.exoplayer.text.TextRenderer>().forEach {
                    it.experimentalSetLegacyDecodingEnabled(true)
                }
            }
        }
        val sources = androidx.media3.exoplayer.source.DefaultMediaSourceFactory(this)
            .experimentalParseSubtitlesDuringExtraction(false)
        val p = ExoPlayer.Builder(this, renderers).setMediaSourceFactory(sources).build()
        screen.player = p
        val start = SystemClock.elapsedRealtime()
        var first = -1L
        var seek = -1L
        var resumed = -1L
        var a = false
        var b = false
        var ended = false
        fun active() = !ended && generation == token && screen.player === p
        fun finish(result: String) {
            if (!active()) return
            ended = true
            val ctr = p.videoDecoderCounters
            android.util.Log.i("LumaProbe", "$file $result first=$first seek=$resumed cues=$a/$b audio=${p.audioDecoderCounters?.renderedOutputBufferCount} frames=${ctr?.renderedOutputBufferCount} dropped=${ctr?.droppedBufferCount} languages=$initialAudio/${p.audioFormat?.language}")
            screen.post { runCase(files, index + 1, token) }
        }
        p.addListener(object : Player.Listener {
            override fun onCues(group: androidx.media3.common.text.CueGroup) {
                android.util.Log.i("LumaProbe", "cueTimeUs=" + group.presentationTimeUs + " count=" + group.cues.size)
                for (cue in group.cues) {
                    if (cue.text.toString().trim() == (if (dual) "光影甲" else "Luma A")) a = true
                    if (cue.text.toString().trim() == (if (dual) "光影乙" else "Luma B") && seek >= 0) b = true
                }
            }
            override fun onRenderedFirstFrame() {
                if (!active()) return
                val now = SystemClock.elapsedRealtime()
                if (first < 0) {
                    first = now - start
                    screen.postDelayed({
                        if (active()) {
                            initialAudio = p.audioFormat?.language
                            if (dual) p.trackSelectionParameters = p.trackSelectionParameters.buildUpon()
                                .setPreferredAudioLanguage("zh").build()
                            seek = SystemClock.elapsedRealtime()
                            p.seekTo(5000)
                        }
                    }, 2000)
                } else if (seek >= 0 && resumed < 0) resumed = now - seek
            }
            override fun onPlaybackStateChanged(state: Int) {
                if (state == Player.STATE_ENDED) finish("ended")
            }
            override fun onPlayerError(error: PlaybackException) = finish(error.errorCodeName)
        })
        if (dual) p.trackSelectionParameters = p.trackSelectionParameters.buildUpon()
            .setPreferredAudioLanguage("en").build()
        val sub = MediaItem.SubtitleConfiguration.Builder(Uri.parse(
            if (dual) "asset:///probe-zh.ass" else "asset:///probe-cues.srt"))
            .setMimeType(if (dual) "text/x-ssa" else "application/x-subrip").setSelectionFlags(androidx.media3.common.C.SELECTION_FLAG_DEFAULT).build()
        p.setMediaItem(MediaItem.Builder().setUri(fixture ?: Uri.parse("asset:///$file")).setSubtitleConfigurations(listOf(sub)).build())
        screen.postDelayed({ finish("timeout") }, 18000)
        p.prepare()
        p.play()
    }

    private fun play(uri: Uri) {
        generation++
        screen.useController = true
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
        generation++
        screen.player?.let {
            position = it.currentPosition
            screen.player = null
            it.release()
        }
        super.onStop()
    }
}
