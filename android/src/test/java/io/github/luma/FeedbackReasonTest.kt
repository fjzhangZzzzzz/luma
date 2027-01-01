package io.github.luma

import org.junit.Assert.*
import org.junit.Test

class FeedbackReasonTest {
    @Test fun matchesWebChoicesAndLabels() {
        assertEquals(mapOf("cast" to "演员", "story" to "剧情", "theme" to "题材",
            "quality" to "画质", "subtitles" to "字幕", "duplicate" to "内容重复"),
            FeedbackReason.entries.associate { it.key to it.label })
        assertEquals("评价原因", FeedbackReason.describe(""))
        assertEquals("其他原因", FeedbackReason.describe("future"))
    }

    @Test fun chooseChangeToggleAndClearOnlyTheReason() {
        var current = ""
        for (option in FeedbackReason.entries) {
            val next = option.toggle(current)
            assertEquals(option.key, next)
            assertEquals("", option.toggle(next))
            current = next
        }
        for (value in FeedbackReason.entries.map { it.key } + "") {
            val body = FeedbackReason.request("file-b", value)
            assertEquals(setOf("action", "id", "reason"), body.keys().asSequence().toSet())
            assertEquals("file-b", body.getString("id"))
            assertEquals("reason-only", body.getString("action"))
            assertEquals(value, body.getString("reason"))
        }
        assertThrows(IllegalArgumentException::class.java) { FeedbackReason.request("file-b", "invalid") }
    }

    @Test fun removedRecommendationCanStillBeExplained() {
        val vote = PreferenceItem("file-b", "Orbit", listOf("A"), rating = "like")
        val similar = PreferenceItem("file-c", "Star", listOf("A"))
        assertFalse(LibraryFilter.SUGGEST.matches(0.0, 0.0, vote.favorite, vote.rating))
        assertTrue(suggestions(listOf(vote.copy(reason = "quality"), similar)).isEmpty())
        assertEquals("file-c", suggestions(listOf(vote.copy(reason = ""), similar)).single().id)
    }
}
