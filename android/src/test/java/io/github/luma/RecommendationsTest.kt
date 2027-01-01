package io.github.luma

import org.junit.Assert.*
import org.junit.Test

class RecommendationsTest {
    private val seed = PreferenceItem("seed", "Seed", listOf(" A ", "A", " "), listOf("Drama"))
    private val cast = PreferenceItem("cast", "Cast", actors = listOf("A"))
    private val genre = PreferenceItem("genre", "Genre", genres = listOf("Drama"))
    private fun rank(vote: PreferenceItem) = suggestions(listOf(vote, genre, cast))

    @Test fun trimDeduplicateAndPrioritizeCast() {
        val rows = rank(seed.copy(favorite = true))
        assertEquals(listOf("cast", "genre"), rows.map { it.id })
        assertEquals(listOf(4.0, 2.0), rows.map { it.score })
        assertEquals(listOf("演员 · A", "题材 · Drama"), rows.flatMap { it.reasons })
        assertEquals(listOf(2.0, 1.0), rank(seed.copy(rating = "like")).map { it.score })
        assertTrue(rank(seed).isEmpty())
    }

    @Test fun scopeByReason() {
        val liked = seed.copy(rating = "like")
        assertEquals("cast", rank(liked.copy(reason = "cast")).single().id)
        assertEquals("genre", rank(liked.copy(reason = "theme")).single().id)
        for (reason in listOf("story", "quality", "subtitles", "duplicate"))
            assertTrue(rank(liked.copy(reason = reason)).isEmpty())
    }

    @Test fun oppositeVotesCancelAndRatedTitlesStayOut() {
        val positive = seed.copy(rating = "like")
        val negative = seed.copy(id = "negative", rating = "dislike", reason = "cast")
        val rows = suggestions(listOf(positive, negative, cast, genre))
        assertEquals("genre", rows.single().id)
        assertTrue(rank(seed.copy(rating = "dislike")).isEmpty())
        assertTrue(suggestions(listOf(positive, cast.copy(favorite = true))).isEmpty())
    }

    @Test fun rareFeaturesOutrankCommonFeatures() {
        val positive = seed.copy(rating = "like", genres = listOf("Drama", "Rare"))
        val rare = genre.copy(id = "rare", genres = listOf("Rare"))
        val common = genre.copy(id = "another")
        val rows = suggestions(listOf(positive, genre, rare, common))
        assertEquals("rare", rows.first().id)
        assertEquals(1.0 / kotlin.math.sqrt(2.0), rows.last().score, 1e-12)
    }
}
