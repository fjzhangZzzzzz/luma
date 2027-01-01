package io.github.luma

import org.junit.Assert.*
import org.junit.Test

class PosterTest {
    @Test fun requiresExactItemRoute() {
        val id = "ab".repeat(32)
        val route = "/api/v1/poster/$id"
        assertEquals(route, posterPath(id, route))
        for (path in listOf("https://example.test$route", "//example.test$route", "$route?query",
            "$route#frag", "$route/..", route.replace(id, "c".repeat(64)))) {
            assertNull(posterPath(id, path))
        }
        assertNull(posterPath("../", "/api/v1/poster/../"))
    }

    @Test fun limitsChunkedResponses() {
        val bytes = ByteArray(65537) { it.toByte() }
        assertArrayEquals(bytes, readPoster(bytes.inputStream(), bytes.size))
        assertNull(readPoster(bytes.inputStream(), bytes.size - 1))
    }

    @Test fun limitsDecodeDimensions() {
        assertNull(posterSample(-1, 100))
        assertNull(posterSample(8192, 8192))
        assertNull(posterSample(8193, 1))
        assertEquals(1, posterSample(256, 384))
        assertEquals(8, posterSample(1600, 2400))
    }

    @Test fun requiresHttpsOrigin() {
        assertEquals("https://example.test:8443", serverOrigin("https://example.test:8443/"))
        for (origin in listOf("http://example.test", "https://user@example.test", "https://example.test/api",
            "https://example.test:65536", "https://example.test?token=x", "https://example.test#frag"))
            assertNull(serverOrigin(origin))
    }
}
