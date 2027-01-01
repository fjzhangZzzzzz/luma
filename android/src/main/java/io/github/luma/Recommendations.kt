package io.github.luma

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
    val reason: String = ""
)

internal data class Suggestion(val id: String, val title: String, val score: Double, val reasons: List<String>)

private data class Feature(val kind: String, val name: String)
private class Signal(var frequency: Int = 0, var weight: Int = 0)

// Match the cast and theme signals in cmd/luma/recommend.js. A tag counts once per title.
internal fun suggestions(items: List<PreferenceItem>): List<Suggestion> {
    val profile = mutableMapOf<Feature, Signal>()
    val fields = items.map { item ->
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
    return items.mapIndexedNotNull { index, item ->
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
