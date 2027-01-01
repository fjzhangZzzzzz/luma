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

    @Test fun storyFallbackNormalizesAndScoresDistinctTermsOnly() {
        val vote = seed.copy(reason = "story", rating = "like", plot = "一个 星际 星际 ＭＯＯＮ")
        val match = PreferenceItem("match", "Match", plot = "星际 moon")
        val unrelated = cast.copy(plot = "一个 the")
        val items = listOf(vote, match, unrelated).associateBy { it.id }
        val row = recommendations(items) { error("offline") }.single()
        assertEquals(match.id, row.id)
        assertEquals(1.0, row.score, 1e-9)
        assertEquals(listOf("剧情相似 · 星际"), row.reasons)
        assertTrue(recommendations(items) { "[]" }.isEmpty())
    }

    @Test fun storyDislikeReducesCastScoreButTechnicalComplaintsDoNot() {
        val castVote = seed.copy(reason = "cast", rating = "like")
        val target = cast.copy(plot = "探险")
        val negative = PreferenceItem("n", "N", plot = "探险", reason = "story", rating = "dislike")
        fun score(vote: PreferenceItem) = suggestions(listOf(castVote, target, vote)).single().score
        assertEquals(1.0, score(negative), 1e-9)
        assertEquals(2.0, score(negative.copy(recommendationExcluded = true)), 1e-9)
        for (reason in listOf("quality", "subtitles", "duplicate"))
            assertEquals(2.0, score(negative.copy(reason = reason)), 1e-9)
    }
}
