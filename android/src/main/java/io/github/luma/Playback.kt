package io.github.luma

import androidx.media3.common.PlaybackException

// Keep subtitle seeking on the same Media3 path exercised by the debug fixtures.
internal fun android.content.Context.playbackRenderers() = object : androidx.media3.exoplayer.DefaultRenderersFactory(this) {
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
}.setEnableDecoderFallback(true)

internal fun playbackFailure(error: PlaybackException): String {
    val message = when (error.errorCode) {
        PlaybackException.ERROR_CODE_DECODER_INIT_FAILED,
        PlaybackException.ERROR_CODE_DECODER_QUERY_FAILED,
        PlaybackException.ERROR_CODE_DECODING_FAILED ->
            "设备解码失败，请关闭其他播放器后重试或换用兼容版本"
        PlaybackException.ERROR_CODE_DECODING_FORMAT_EXCEEDS_CAPABILITIES,
        PlaybackException.ERROR_CODE_DECODING_FORMAT_UNSUPPORTED ->
            "设备不支持此编码或分辨率，请换用兼容版本"
        PlaybackException.ERROR_CODE_AUDIO_TRACK_INIT_FAILED,
        PlaybackException.ERROR_CODE_AUDIO_TRACK_WRITE_FAILED ->
            "音频输出失败，请检查耳机或电视音频设置"
        PlaybackException.ERROR_CODE_PARSING_CONTAINER_UNSUPPORTED,
        PlaybackException.ERROR_CODE_PARSING_CONTAINER_MALFORMED ->
            "无法读取视频封装，请检查文件是否完整"
        in 2000..2999 -> "读取媒体失败，请检查网络和服务器后重试"
        else -> "播放失败，按返回键回到媒体库"
    }
    return "$message · ${error.errorCode}"
}
