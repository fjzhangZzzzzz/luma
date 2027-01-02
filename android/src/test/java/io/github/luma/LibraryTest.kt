package io.github.luma

import org.junit.Assert.*
import org.junit.Test

class LibraryTest {
    @Test fun deviceIdIsOptionalAndOnlyPositiveDecimal() {
        assertEquals(42L, parseDeviceId("42"))
        assertEquals(Long.MAX_VALUE, parseDeviceId(Long.MAX_VALUE.toString()))
        for (raw in listOf(null, "", "0", "-2", "+3", " 4", "5,6", "7\n", "9223372036854775808", "invalid"))
            assertNull(parseDeviceId(raw))
    }

    @Test fun playNextOnlyWithinAnUnambiguousSeason() {
        val rows = mapOf(
            "one" to Episode("Show", 1, 1, "First"),
            "two" to Episode("Show", 1, 2, "Second"),
            "four" to Episode("Show", 1, 4, "Fourth"),
            "special" to Episode("Show", 0, 1, "Special"),
            "other" to Episode("Other", 1, 3, "Third"),
            "season" to Episode("Show", 2, 3, "Third")
        )
        assertEquals(mapOf("one" to "two"), nextEpisodes(rows))
        assertTrue(nextEpisodes(rows + ("cut" to rows.getValue("two"))).isEmpty())
        assertTrue(nextEpisodes(rows + ("cut" to rows.getValue("one"))).isEmpty())
    }

    @Test fun deviceSetupRequiresCanonicalHttpsAndPin() {
        val origin = "https://10.0.0.1:18497"
        val pin = "0123456789aBcDeF".repeat(4)
        val line = "LUMA1 $origin $pin"
        val setup = requireNotNull(parseDeviceSetup(line))
        assertEquals(origin, setup.origin)
        assertEquals(pin, setup.pin)
        for (bad in listOf("http://example.test", "https://user:pass@example.test", "$origin/",
            "$origin/media", "$origin?q", "$origin#x", "https://example.test:65536", "HTTPS://example.test"))
            assertNull(parseDeviceSetup("LUMA1 $bad $pin"))
        for (bad in listOf("LUMA2 $origin $pin", "LUMA1 $origin", "LUMA1 $origin ", line.dropLast(1),
            line + "0", line.dropLast(1) + "g", "$line extra", "$line\n", " $line", "LUMA1  $origin $pin"))
            assertNull(parseDeviceSetup(bad))
    }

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
