package io.github.luma

import org.junit.Assert.*
import org.junit.Test
import java.io.FileNotFoundException
import java.net.SocketTimeoutException

class CurationTest {
    private val profile = listOf(
        PreferenceItem("seen", "Seen", listOf("A"), favorite = true),
        PreferenceItem("vote", "Vote", rating = "dislike"),
        PreferenceItem("a", "A", listOf("A")),
        PreferenceItem("b", "B")
    ).associateBy { it.id }

    @Test fun keepsRemoteOrderAndExplanationsOnlyForEligibleTitles() {
        val picks = recommendations(profile) {
            """[{"id":"b","score":7,"why":["剧情相似 · 海底","题材 · 搜救"]},
                {"id":"unknown","score":6,"why":[]},{"id":"vote","score":5,"why":[]},
                {"id":"seen","score":4,"why":[]},{"id":"b","score":3,"why":[]},
                {"id":"a","score":2,"why":["演员 · A"]}]"""
        }
        assertEquals(listOf("b", "a"), picks.map { it.id })
        assertEquals(listOf("剧情相似 · 海底", "题材 · 搜救"), picks.first().reasons)
        assertEquals(7.0, picks.first().score, 0.0)
    }

    @Test fun excludedItemsStayInLibraryButNeverAppearInRecommendations() {
        val hidden = profile.getValue("a").copy(recommendationExcluded = true)
        val library = profile + ("a" to hidden)
        val remote = recommendations(library) {
            """[{"id":"a","score":10,"why":["A"]},{"id":"b","score":1,"why":["B"]}]"""
        }
        assertEquals(listOf("b"), remote.map { it.id })
        assertTrue(recommendations(library) { throw SocketTimeoutException() }.isEmpty())
        assertEquals("A", library.getValue("a").title)
        assertTrue(hidden.copy(rating = "like").copy(rating = "").recommendationExcluded)
    }

    @Test fun excludedFeedbackIsNotUsedToBuildLocalRecommendations() {
        val hidden = profile.getValue("seen").copy(recommendationExcluded = true)
        val library = profile + ("seen" to hidden)
        assertTrue(suggestions(library.values.toList()).isEmpty())
        assertEquals("a", suggestions(profile.values.toList()).single().id)
    }

    @Test fun honorsEmptyRemoteResults() {
        assertTrue(recommendations(profile) { "[]" }.isEmpty())
    }

    @Test fun fallbackSurvivesMissingMalformedAndTemporaryFailure() {
        val local = suggestions(profile.values.toList())
        assertEquals("a", local.single().id)
        assertEquals(local, recommendations(profile) { throw FileNotFoundException() })
        assertEquals(local, recommendations(profile) { throw SocketTimeoutException() })
        assertEquals(local, recommendations(profile) { "invalid" })
        assertEquals(local, recommendations(profile) { "[{}]" })
    }

    @Test fun seasonAndEpisodeOrderingIsNumeric() {
        val first = Episode("Orbit", 2, 2, "Dawn")
        val second = Episode("Orbit", 2, 10, "Dusk")
        val third = Episode("Orbit", 10, 1, "Orbit")
        val other = Episode("Sky", 1, 1, "Fog")
        val items = listOf(other, third, second, first).sortedWith(Episode.order)
        assertEquals(listOf(first, second, third, other), items)
        assertEquals(listOf(first, second), items.filter { it.matches("Orbit", 2) })
        assertEquals(3, items.count { it.matches("Orbit", null) })
        assertEquals("Orbit · 第 2 季 · 第 2 集 · Dawn", first.label)
        assertEquals("Orbit · 第 10 季 · 第 1 集", third.label)
    }
}
