package io.github.luma

import java.net.URI

internal fun serverOrigin(input: String): String? {
    val uri = runCatching { URI(input.trim()) }.getOrNull() ?: return null
    if (!uri.scheme.equals("https", true) || uri.host.isNullOrBlank() ||
        uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null ||
        uri.rawPath !in listOf("", "/") || uri.rawAuthority.endsWith(":") ||
        (uri.port != -1 && uri.port !in 1..65535)) return null
    return "https://${uri.rawAuthority}"
}

// Stored origins must match verbatim. Only debug builds may restore the fixed ADB tunnel.
internal fun sessionOrigin(value: String): String? {
    if (BuildConfig.DEBUG && value.isNotEmpty() && value == BuildConfig.ADB_ORIGIN) return value
    return value.takeIf { serverOrigin(it) == it }
}
