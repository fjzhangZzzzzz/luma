package io.github.luma

import org.json.JSONArray
import java.text.Collator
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
    val recommendationExcluded: Boolean = false
)

internal data class Suggestion(val id: String, val title: String, val score: Double, val reasons: List<String>)

private data class Feature(val kind: String, val name: String)
private class Signal(var frequency: Int = 0, var weight: Int = 0)

// Match the cast and theme signals in cmd/luma/recommend.js. A tag counts once per title.
internal fun suggestions(items: List<PreferenceItem>): List<Suggestion> {
    val profile = mutableMapOf<Feature, Signal>()
    val eligible = items.filterNot { it.recommendationExcluded }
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
