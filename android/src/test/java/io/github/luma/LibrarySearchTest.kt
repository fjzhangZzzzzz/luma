package io.github.luma

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class LibrarySearchTest {
    private val search = LibrarySearch("Ｃafé Moon", listOf("Aria", "Leon"), listOf("Drama", "奇幻"), "2024")

    @Test fun requiresEveryTermInAnyOrderAcrossFields() {
        assertTrue(search.matches("  奇幻\tRIA\nmoon  2024 dram  "))
        assertFalse(search.matches("Moon Aria 2023"))
    }

    @Test fun normalizesMetadataAndQuery() {
        assertTrue(search.matches("cafe\u0301\u3000ＭＯＯＮ\u00a0２４"))
    }

    @Test fun singleTermCannotSpanValues() {
        assertFalse(search.matches("arialeon"))
        assertFalse(search.matches("drama奇幻"))
    }

    @Test fun emptyMetadataMatchesOnlyBlankQueries() {
        val empty = LibrarySearch("", emptyList(), emptyList(), "")
        assertTrue(empty.matches(""))
        assertTrue(empty.matches(" \t\u3000"))
        assertFalse(empty.matches("a"))
    }
}
