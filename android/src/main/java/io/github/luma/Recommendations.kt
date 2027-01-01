package io.github.luma

import org.json.JSONArray
import java.text.Collator
import java.text.Normalizer
import kotlin.math.ln
import java.util.Locale
import kotlin.math.sqrt

internal data class PreferenceItem(
    val id: String,
    val title: String,
    val actors: List<String> = emptyList(),
    val genres: List<String> = emptyList(),
    val favorite: Boolean = false,
    val rating: String = "",
    val reason: String = "",
    val recommendationExcluded: Boolean = false,
    val plot: String = ""
)

internal data class Suggestion(val id: String, val title: String, val score: Double, val reasons: List<String>)

private data class Feature(val kind: String, val name: String)
private class Signal(var frequency: Int = 0, var weight: Int = 0)

// Match the cast and theme signals in cmd/luma/recommend.js. A tag counts once per title.
internal fun suggestions(items: List<PreferenceItem>): List<Suggestion> {
    val profile = mutableMapOf<Feature, Signal>()
    val eligible = items.filterNot { it.recommendationExcluded }
    val story = if (eligible.any { it.storyVote() != 0 }) StoryProfile(eligible) else null
    val fields = eligible.map { item ->
        val vote = when (item.rating) {
            "like" -> 1
            "dislike" -> -1
            else -> 0
        }
        val features = linkedSetOf<Feature>()
        fun add(kind: String, names: List<String>) {
            for (raw in names) {
                val feature = Feature(kind, raw.trim())
                if (feature.name.isEmpty() || !features.add(feature)) continue
                val signal = profile.getOrPut(feature) { Signal() }
                signal.frequency++
                if (item.favorite) signal.weight += 2
                if (item.reason.isEmpty() || item.reason == kind) signal.weight += vote
            }
        }
        add("cast", item.actors)
        add("theme", item.genres)
        features
    }
    val collator = Collator.getInstance(Locale.CHINA)
    return eligible.mapIndexedNotNull { index, item ->
        if (item.favorite || item.rating.isNotEmpty()) return@mapIndexedNotNull null
        var score = 0.0
        val why = mutableListOf<String>()
        for (feature in fields[index]) {
            val signal = profile.getValue(feature)
            val weight = signal.weight / sqrt(maxOf(1, signal.frequency - 1).toDouble())
            val cast = feature.kind == "cast"
            score += weight * if (cast) 2 else 1
            if (weight > 0) why.add((if (cast) "演员 · " else "题材 · ") + feature.name)
        }
        if (story != null) score += story.score(item.plot, why)
        if (score > 0) Suggestion(item.id, item.title, score, why) else null
    }.sortedWith { a, b ->
        val rank = b.score.compareTo(a.score)
        if (rank != 0) rank else collator.compare(a.title, b.title)
    }
}

// An empty response is authoritative. Failure of this optional endpoint must not invalidate
// a successful state write, interrupt playback, or expose titles outside the active library.
internal fun recommendations(profile: Map<String, PreferenceItem>, fetch: () -> String): List<Suggestion> {
    return try {
        val rows = JSONArray(fetch())
        require(rows.length() <= 12)
        val seen = mutableSetOf<String>()
        buildList {
            for (index in 0 until rows.length()) {
                val row = rows.getJSONObject(index)
                val id = row.getString("id")
                val item = profile[id] ?: continue
                if (item.recommendationExcluded || item.favorite || item.rating.isNotEmpty() || !seen.add(id)) continue
                val score = row.getDouble("score")
                require(score.isFinite())
                val why = row.getJSONArray("why")
                val reasons = List(why.length()) { why.getString(it).trim() }.filter { it.isNotEmpty() }
                add(Suggestion(id, item.title, score, reasons))
            }
        }
    } catch (_: Exception) {
        suggestions(profile.values.toList())
    }
}

private val storyStop = ("the and for from that this with into are was were has her his their they who " +
    "when after while about through but one two she him its 的是 一个 一名 他的 她的 他们 自己 发现 为了 故事").split(' ').toSet()
private val storyWords = Regex("""\p{sc=Han}+|[a-z]{3,}""")

private fun storyTerms(plot: String): Set<String> {
    val terms = linkedSetOf<String>()
    val text = Normalizer.normalize(plot, Normalizer.Form.NFKC).lowercase(Locale.ROOT)
    for (match in storyWords.findAll(text)) {
        val word = match.value
        if (word.first() in 'a'..'z') {
            if (word !in storyStop) terms.add(word)
            continue
        }
        var previous = 0
        var current = word.offsetByCodePoints(0, 1)
        while (current < word.length) {
            val end = word.offsetByCodePoints(current, 1)
            val pair = word.substring(previous, end)
            if (pair !in storyStop) terms.add(pair)
            previous = current
            current = end
        }
    }
    return terms
}

private fun PreferenceItem.storyVote() = when {
    reason != "story" -> 0
    rating == "like" -> 1
    rating == "dislike" -> -1
    else -> 0
}

// Re-tokenize one synopsis at a time to avoid retaining a full document matrix on TV.
private class StoryProfile(items: List<PreferenceItem>) {
    private val frequency = mutableMapOf<String, Int>()
    private val weights = mutableMapOf<String, Double>()
    private var documents = 0

    init {
        for (item in items) {
            val terms = storyTerms(item.plot)
            if (terms.isEmpty()) continue
            documents++
            for (term in terms) frequency[term] = (frequency[term] ?: 0) + 1
        }
        for (item in items) {
            val vote = item.storyVote()
            if (vote != 0) vector(item.plot) { term, weight ->
                weights[term] = (weights[term] ?: 0.0) + vote * weight
            }
        }
    }

    private fun vector(plot: String, visit: (String, Double) -> Unit) {
        val terms = storyTerms(plot)
        val values = DoubleArray(terms.size)
        var sum = 0.0
        terms.forEachIndexed { index, term ->
            val value = 1 + ln((documents + 1.0) / (frequency.getValue(term) + 1.0))
            values[index] = value
            sum += value * value
        }
        val norm = sqrt(sum)
        terms.forEachIndexed { index, term -> visit(term, values[index] / norm) }
    }

    fun score(plot: String, why: MutableList<String>): Double {
        var score = 0.0
        var best = 0.0
        var keyword = ""
        vector(plot) { term, weight ->
            val contribution = (weights[term] ?: 0.0) * weight
            score += contribution
            if (contribution > best) {
                best = contribution
                keyword = term
            }
        }
        if (score > 0) why.add("剧情相似 · $keyword")
        return score
    }
}
