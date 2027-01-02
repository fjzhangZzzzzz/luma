package io.github.luma

import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.io.IOException
import java.net.InetAddress
import java.security.KeyStore
import java.security.MessageDigest
import java.util.UUID
import javax.net.ssl.KeyManagerFactory
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLServerSocket
import kotlin.concurrent.thread

class DeviceServerTest {
    @get:Rule val folder = TemporaryFolder()

    @Test fun explicitLanHttpRequiresPrivateLiteralPortAndNoPin() {
        val digest = "ab".repeat(32)
        for (host in listOf("10.1.2.3", "172.16.0.1", "172.31.255.254", "192.168.1.2")) {
            val origin = "http://$host:8096"
            assertEquals(origin, sessionOrigin(origin))
            val server = requireNotNull(parseDeviceSetup("LUMA1 $origin -"))
            assertEquals("", server.pin)
            val request = server.open("/api/v1/pair")
            assertEquals("$origin/api/v1/pair", request.url.toString())
            assertFalse(request.instanceFollowRedirects)
            assertNull(parseDeviceSetup("LUMA1 $origin $digest"))
            assertThrows(IllegalArgumentException::class.java) { DeviceServer(origin, digest) }
        }
        assertNull(parseDeviceSetup("LUMA1 https://192.168.1.2:8096 -"))
        for (authority in listOf("10.0.0.1", "10.0.0.1:0", "10.0.0.1:65536", "10.0.0.1:80/api",
            "172.15.0.1:80", "172.32.0.1:80", "192.169.0.1:80", "169.254.0.1:80", "8.8.8.8:80",
            "010.0.0.1:80", "10.1:80", "10.0.0.256:80", "10.0.0.1.example:80", "[::1]:80",
            "user@10.0.0.1:80", "10.0.0.1:80?q", "10.0.0.1:80#frag")) {
            assertNull(authority, serverOrigin("http://$authority"))
            assertNull(parseDeviceSetup("LUMA1 http://$authority -"))
        }
    }

    @Test fun validatesScopeAndFingerprint() {
        val digest = "ab".repeat(32)
        for (value in listOf(digest.dropLast(1), digest + "0", "z".repeat(64), " $digest")) {
            assertThrows(IllegalArgumentException::class.java) { DeviceServer("https://example.test", value) }
        }
        assertThrows(IllegalArgumentException::class.java) { DeviceServer("http://127.0.0.1:18097", digest) }
        val origin = DeviceServer("https://example.test:8443", digest.uppercase())
        for (value in listOf("//example.org/api/v1/pair", "https://example.org/api/v1/pair")) {
            assertThrows(IllegalArgumentException::class.java) { origin.open(value) }
        }
        for (path in listOf("pair", "poster/test", "media/test")) {
            val request = origin.open("/api/v1/$path")
            assertEquals("https://example.test:8443/api/v1/$path", request.url.toString())
            assertFalse(request.instanceFollowRedirects)
        }
    }

    // Short-lived JVM fixtures. Only a loopback socket is exposed, and no keys enter source control.
    private fun withServer(san: String, expired: Boolean = false, test: (String, String) -> Unit) {
        val store = File(folder.root, "fixture.p12")
        val password = UUID.randomUUID().toString()
        val command = mutableListOf(File(System.getProperty("java.home"), "bin/keytool").path,
            "-genkeypair", "-alias", "endpoint", "-keystore", store.path, "-storetype", "PKCS12",
            "-storepass", password, "-keyalg", "EC", "-dname", "CN=fixture", "-ext", "SAN=$san",
            "-ext", "EKU=serverAuth", "-validity", "2")
        if (expired) command.addAll(listOf("-startdate", "-7d"))
        val tool = ProcessBuilder(command).redirectErrorStream(true).start()
        tool.inputStream.use { it.readBytes() }
        assertEquals(0, tool.waitFor())
        val keys = KeyStore.getInstance("PKCS12")
        store.inputStream().use { keys.load(it, password.toCharArray()) }
        val hash = MessageDigest.getInstance("SHA-256").digest(keys.getCertificate("endpoint").encoded)
            .joinToString("") { "%02x".format(it) }
        val km = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm())
        km.init(keys, password.toCharArray())
        val ssl = SSLContext.getInstance("TLS").apply { init(km.keyManagers, null, null) }
        val address = InetAddress.getByName("127.0.0.1")
        val listener = ssl.serverSocketFactory.createServerSocket(0, 8, address) as SSLServerSocket
        val responder = thread(isDaemon = true) {
            while (!listener.isClosed) {
                try {
                    listener.accept().use { client ->
                        client.soTimeout = 5000
                        val reader = client.getInputStream().bufferedReader()
                        while (!reader.readLine().isNullOrEmpty()) Unit
                        client.getOutputStream().write("HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n".toByteArray())
                    }
                } catch (_: IOException) { /* Rejected handshakes are expected. */ }
            }
        }
        try {
            test("https://127.0.0.1:${listener.localPort}", hash)
        } finally {
            listener.close()
            responder.join(6000)
        }
    }

    private fun status(origin: String, pin: String): Int {
        val connection = DeviceServer(origin, pin).open("/api/v1/pair")
        connection.connectTimeout = 5000
        connection.readTimeout = 5000
        return try { connection.responseCode } finally { connection.disconnect() }
    }

    @Test fun acceptsOnlyExplicitExactCertificate() = withServer("IP:127.0.0.1") { origin, pin ->
        assertEquals(204, status(origin, pin.uppercase()))
        assertThrows(javax.net.ssl.SSLException::class.java) { status(origin, "00".repeat(32)) }
        assertThrows(javax.net.ssl.SSLException::class.java) { status(origin, "") }
    }

    @Test fun matchingPinStillRequiresHost() = withServer("DNS:fixture.invalid") { origin, pin ->
        assertThrows(javax.net.ssl.SSLException::class.java) { status(origin, pin) }
        Unit
    }

    @Test fun matchingPinStillRequiresValidity() = withServer("IP:127.0.0.1", expired = true) { origin, pin ->
        assertThrows(javax.net.ssl.SSLException::class.java) { status(origin, pin) }
        Unit
    }
}
