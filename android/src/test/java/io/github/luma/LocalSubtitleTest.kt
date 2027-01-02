package io.github.luma

import org.junit.Assert.*
import org.junit.Test

class LocalSubtitleTest {
    @Test fun acceptsUtf8SrtAndWebVttWithBom() {
        assertEquals("application/x-subrip", readSubtitle(
            "1\r\n00:00:01,000 --> 00:00:02,000\r\n你好".byteInputStream()).mime)
        assertEquals("text/vtt", readSubtitle(
            "\uFEFFWEBVTT demo\n\n00:01.000 --> 00:02.000\nHello".byteInputStream()).mime)
    }

    @Test fun rejectsBinaryInvalidUtf8OversizeAndUnsupportedText() {
        for (bad in listOf(byteArrayOf(), "WEBVTT\u0000".toByteArray(), "hello".toByteArray(),
            "WEBVTT\n".toByteArray() + 0xff.toByte(), "WEBVTT\n".toByteArray() + ByteArray(MAX_SUBTITLE_BYTES) { 65 })) {
            assertThrows(Exception::class.java) { readSubtitle(bad.inputStream()) }
        }
    }
}
