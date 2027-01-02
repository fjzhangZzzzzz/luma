package io.github.luma

import android.net.Uri
import androidx.media3.common.C
import androidx.media3.common.Format
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.datasource.ByteArrayDataSource
import androidx.media3.exoplayer.source.MediaSource
import androidx.media3.exoplayer.source.MergingMediaSource
import androidx.media3.exoplayer.source.SingleSampleMediaSource
import androidx.media3.extractor.text.DefaultSubtitleParserFactory
import androidx.media3.extractor.text.SubtitleParser
import java.io.ByteArrayOutputStream
import java.io.InputStream

internal const val LOCAL_TRACK = "luma-local-subtitle"
internal const val MAX_SUBTITLE_BYTES = 2 * 1024 * 1024

internal class LocalSubtitle(private val bytes: ByteArray, val mime: String) {
    fun validate() {
        val parser = DefaultSubtitleParserFactory().create(Format.Builder().setSampleMimeType(mime).build())
        var found = false
        parser.parse(bytes, SubtitleParser.OutputOptions.allCues()) {
            if (it.cues.isNotEmpty()) found = true
        }
        require(found)
    }

    // This source has no access to the authenticated HTTP factory or the document URI.
    fun merge(video: MediaSource): MediaSource {
        val config = MediaItem.SubtitleConfiguration.Builder(Uri.parse("memory:///subtitle"))
            .setId(LOCAL_TRACK).setLabel("本地字幕").setMimeType(mime)
            .setSelectionFlags(C.SELECTION_FLAG_DEFAULT).build()
        val text = SingleSampleMediaSource.Factory { ByteArrayDataSource(bytes) }
            .setTrackId(LOCAL_TRACK).createMediaSource(config, C.TIME_UNSET)
        return MergingMediaSource(video, text)
    }
}

internal fun readSubtitle(input: InputStream): LocalSubtitle {
    val output = ByteArrayOutputStream()
    val buffer = ByteArray(8192)
    while (true) {
        val count = input.read(buffer)
        if (count < 0) break
        require(count > 0 && output.size() + count <= MAX_SUBTITLE_BYTES)
        output.write(buffer, 0, count)
    }
    val bytes = output.toByteArray()
    val text = bytes.decodeToString(throwOnInvalidSequence = true).removePrefix("\uFEFF")
    require('\u0000' !in text)
    val header = text.lineSequence().first().trim()
    val mime = when {
        header == "WEBVTT" || header.startsWith("WEBVTT ") || header.startsWith("WEBVTT\t") -> MimeTypes.TEXT_VTT
        header.toIntOrNull() != null && "-->" in text -> MimeTypes.APPLICATION_SUBRIP
        else -> error("Unsupported subtitle")
    }
    return LocalSubtitle(bytes, mime)
}
