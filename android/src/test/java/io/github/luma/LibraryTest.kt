package io.github.luma

import org.junit.Assert.*
import org.junit.Test

class LibraryTest {
    @Test fun exactSessionOrigin() {
        val adb = "http://127.0.0.1:18097"
        assertEquals(if (BuildConfig.DEBUG) adb else null, sessionOrigin(adb))
        assertNull(serverOrigin(adb))
        for (value in listOf("", "$adb/", " $adb", "$adb?x", "$adb#x", "$adb.evil",
            "http://localhost:18097", "http://127.0.0.1:18096", "https://example.test/"))
            assertNull(sessionOrigin(value))
        assertEquals("https://example.test", sessionOrigin("https://example.test"))
    }

    @Test fun unfinishedProgressOnly() {
        fun resume(t: Double, d: Double) = LibraryFilter.RESUME.matches(t, d, false, "")
        assertTrue(resume(1.0, 60.0))
        assertTrue(resume(1.0, 0.0))
        assertFalse(resume(0.0, 60.0))
        assertFalse(resume(60.0, 60.0))
        assertFalse(resume(61.0, 60.0))
    }

    @Test fun favoriteAndLikeAreIndependent() {
        assertTrue(LibraryFilter.ALL.matches(0.0, 0.0, false, "dislike"))
        assertTrue(LibraryFilter.FAVORITES.matches(0.0, 0.0, true, "dislike"))
        assertFalse(LibraryFilter.LIKED.matches(0.0, 0.0, true, "dislike"))
        assertFalse(LibraryFilter.FAVORITES.matches(0.0, 0.0, false, "like"))
        assertTrue(LibraryFilter.LIKED.matches(0.0, 0.0, false, "like"))
    }
}
