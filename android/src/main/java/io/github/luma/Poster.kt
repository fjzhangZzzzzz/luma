package io.github.luma

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL

private const val MAX_BYTES = 8 * 1024 * 1024

internal fun posterPath(id: String, path: String): String? {
    if (!id.matches(Regex("[a-f0-9]{64}"))) return null
    return "/api/v1/poster/$id".takeIf { it == path }
}

internal fun readPoster(input: InputStream, limit: Int = MAX_BYTES): ByteArray? {
    val bytes = ByteArrayOutputStream()
    val buffer = ByteArray(16384)
    while (true) {
        val count = input.read(buffer)
        if (count < 0) return bytes.toByteArray()
        if (count == 0 || count > limit - bytes.size()) return null
        bytes.write(buffer, 0, count)
    }
}

internal fun posterSample(width: Int, height: Int): Int? {
    if (width !in 1..8192 || height !in 1..8192 || width.toLong() * height > 32_000_000) return null
    var sample = 1
    while (maxOf(width, height) > 384 * sample) sample *= 2
    return sample
}

internal fun loadPoster(origin: String, id: String, path: String, bearer: String, expired: () -> Unit): Bitmap? {
    val route = posterPath(id, path) ?: return null
    val c = URL(origin + route).openConnection() as HttpURLConnection
    try {
        c.instanceFollowRedirects = false
        c.useCaches = false
        c.connectTimeout = 4000
        c.readTimeout = 6000
        c.setRequestProperty("Authorization", "Bearer $bearer")
        if (c.responseCode == 401) expired()
        if (c.responseCode != 200 || c.contentLengthLong > MAX_BYTES) return null
        val type = c.contentType?.substringBefore(';')
        if (type != "image/jpeg" && type != "image/png") return null
        val bytes = c.inputStream.use { readPoster(it) } ?: return null
        val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
        if (options.outMimeType != type) return null
        options.inSampleSize = posterSample(options.outWidth, options.outHeight) ?: return null
        options.inJustDecodeBounds = false
        return BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
    } finally {
        c.disconnect()
    }
}
