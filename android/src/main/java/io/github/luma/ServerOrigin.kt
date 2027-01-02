package io.github.luma

import java.net.URI

internal fun serverOrigin(input: String): String? {
    val uri = runCatching { URI(input.trim()) }.getOrNull() ?: return null
    if (uri.host.isNullOrBlank() ||
        uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null ||
        uri.rawPath !in listOf("", "/") || uri.rawAuthority.endsWith(":") ||
        (uri.port != -1 && uri.port !in 1..65535)) return null
    if (uri.scheme.equals("https", true)) return "https://${uri.rawAuthority}"
    if (!uri.scheme.equals("http", true) || uri.port !in 1..65535 ||
        uri.rawAuthority != "${uri.host}:${uri.port}") return null

    // Only canonical dotted-decimal RFC 1918 literals. Never resolve a hostname to authorize HTTP.
    val octets = uri.host.split('.').map {
        val n = it.toIntOrNull() ?: return null
        if (n !in 0..255 || it != n.toString()) return null
        n
    }
    if (octets.size != 4) return null
    val (a, b) = octets
    if (a != 10 && !(a == 172 && b in 16..31) && !(a == 192 && b == 168)) return null
    return "http://${uri.rawAuthority}"
}

// Stored origins must match verbatim. Only debug builds may restore the fixed ADB tunnel.
internal fun sessionOrigin(value: String): String? {
    if (BuildConfig.DEBUG && value.isNotEmpty() && value == BuildConfig.ADB_ORIGIN) return value
    return value.takeIf { serverOrigin(it) == it }
}
