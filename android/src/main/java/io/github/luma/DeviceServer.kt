package io.github.luma

import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import javax.net.ssl.HttpsURLConnection
import javax.net.ssl.SSLContext
import javax.net.ssl.X509TrustManager

internal fun validPin(value: String) = value.isEmpty() || value.matches(Regex("[a-fA-F0-9]{64}"))

internal fun parseDeviceSetup(line: String): DeviceServer? {
    if (!line.startsWith("LUMA1 ")) return null
    val parts = line.split(' ', limit = 4)
    if (parts.size != 3) return null
    val (_, origin, pin) = parts
    if (serverOrigin(origin) != origin) return null
    if (origin.startsWith("http://")) return if (pin == "-") DeviceServer(origin) else null
    if (pin.isEmpty() || !validPin(pin)) return null
    return DeviceServer(origin, pin)
}

// The immutable server is captured together with the bearer for each media and poster request.
internal class DeviceServer(val origin: String, val pin: String = "") {
    init {
        require(sessionOrigin(origin) != null)
        require(validPin(pin) && (pin.isEmpty() || origin.startsWith("https://")))
    }

    private val sockets by lazy {
        SSLContext.getInstance("TLS").apply {
            init(null, arrayOf(PinnedLeaf(pin)), null)
        }.socketFactory
    }

    fun open(path: String): HttpURLConnection {
        require(path.startsWith("/api/v1/"))
        val connection = URL(origin + path).openConnection() as HttpURLConnection
        connection.instanceFollowRedirects = false
        connection.useCaches = false
        if (pin.isNotEmpty()) {
            // Retain the platform hostname verifier. No changes to process or device trust.
            (connection as HttpsURLConnection).sslSocketFactory = sockets
        }
        return connection
    }
}

private class PinnedLeaf(pin: String) : X509TrustManager {
    private val digest = ByteArray(32) { pin.substring(2 * it, 2 * it + 2).toInt(16).toByte() }

    override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()

    override fun checkClientTrusted(chain: Array<out X509Certificate>, authType: String) {
        throw CertificateException("Client certificates unsupported")
    }

    override fun checkServerTrusted(chain: Array<out X509Certificate>, authType: String) {
        val leaf = chain.firstOrNull() ?: throw CertificateException("Missing server certificate")
        val actual = MessageDigest.getInstance("SHA-256").digest(leaf.encoded)
        if (!MessageDigest.isEqual(digest, actual)) throw CertificateException("Server certificate changed")
        leaf.checkValidity()
        val usages = leaf.extendedKeyUsage
        if (usages != null && "1.3.6.1.5.5.7.3.1" !in usages && "2.5.29.37.0" !in usages)
            throw CertificateException("Not a TLS server certificate")
    }
}

internal fun parseDeviceId(value: String?): Long? =
    value?.takeIf { it.all { ch -> ch in '0'..'9' } }?.toLongOrNull()?.takeIf { it > 0 }
