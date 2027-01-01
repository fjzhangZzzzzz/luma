package io.github.luma

import android.net.Uri
import androidx.media3.common.C
import androidx.media3.datasource.BaseDataSource
import androidx.media3.datasource.DataSpec
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection

// Bearer credentials must never follow a redirect, even to another HTTPS origin.
internal class MediaStream(
    private val server: DeviceServer,
    private val path: String,
    private val token: String,
    private val timings: StreamTimings,
    private val unauthorized: () -> Unit
) : BaseDataSource(true) {
    private val url = server.origin + path
    private var connection: HttpURLConnection? = null
    private var stream: InputStream? = null
    private var firstRead = true
    private var remaining = C.LENGTH_UNSET.toLong()

    override fun open(spec: DataSpec): Long {
        if (spec.uri.toString() != url) throw IOException("Unexpected media URL")
        transferInitializing(spec)
        timings.start()
        val c = server.open(path)
        connection = c
        c.connectTimeout = 8000
        c.readTimeout = 15000
        c.setRequestProperty("Authorization", "Bearer $token")
        c.setRequestProperty("Accept-Encoding", "identity")
        val bounded = spec.length != C.LENGTH_UNSET.toLong()
        if (spec.position > 0 || bounded) {
            val end = if (bounded) (spec.position + spec.length - 1).toString() else ""
            c.setRequestProperty("Range", "bytes=${spec.position}-$end")
        }
        val status = c.responseCode
        timings.response()
        if (status == 401) unauthorized()
        if (status == 206) {
            if (c.getHeaderField("Content-Range")?.startsWith("bytes ${spec.position}-") != true)
                throw IOException("Unexpected media range")
        } else if (status != 200 || spec.position != 0L) throw IOException("Media HTTP $status")
        remaining = if (bounded) spec.length else c.contentLengthLong
        stream = c.inputStream
        transferStarted(spec)
        return remaining
    }

    override fun getUri(): Uri? = connection?.let { Uri.parse(url) }

    override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
        if (length == 0) return 0
        if (remaining == 0L) return C.RESULT_END_OF_INPUT
        val limit = if (remaining < 0) length else minOf(length.toLong(), remaining).toInt()
        val count = checkNotNull(stream).read(buffer, offset, limit)
        if (count > 0) {
            if (firstRead) {
                timings.firstByte()
                firstRead = false
            }
            if (remaining > 0) remaining -= count
            bytesTransferred(count)
        } else if (count < 0 && remaining > 0) throw java.io.EOFException()
        return count
    }

    override fun close() {
        try {
            stream?.close()
        } finally {
            connection?.disconnect()
            connection = null
            if (stream != null) {
                stream = null
                transferEnded()
            }
        }
    }
}
