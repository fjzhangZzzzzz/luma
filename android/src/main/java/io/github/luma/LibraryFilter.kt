package io.github.luma

internal enum class LibraryFilter(val label: String) {
    ALL("全部"), SUGGEST("推荐"), RESUME("继续观看"), FAVORITES("收藏"), LIKED("喜欢"), SERIES("剧集");

    fun matches(position: Double, duration: Double, favorite: Boolean, rating: String): Boolean = when (this) {
        ALL, SERIES -> true
        SUGGEST -> !favorite && rating.isEmpty()
        RESUME -> position > 0 && (duration <= 0 || position < duration)
        FAVORITES -> favorite
        LIKED -> rating == "like"
    }
}

internal data class Episode(val series: String, val season: Int, val episode: Int, val title: String) {
    val label: String
        get() = listOfNotNull(
            series,
            if (season > 0) "第 ${season} 季" else null,
            if (episode > 0) "第 ${episode} 集" else null,
            title.takeIf { it.isNotBlank() && it != series }
        ).joinToString(" · ")

    fun matches(show: String?, number: Int?): Boolean =
        (show == null || series == show) && (number == null || season == number)

    companion object {
        val order = compareBy(Episode::series, Episode::season, Episode::episode, Episode::title)
    }
}

// Never jump a gap, pick a cut arbitrarily or cross a season boundary.
internal fun nextEpisodes(rows: Map<String, Episode>): Map<String, String> {
    val slots = rows.entries.filter {
        it.value.series.isNotBlank() && it.value.season > 0 && it.value.episode > 0
    }.groupBy { (_, ep) -> Triple(ep.series, ep.season, ep.episode) }
    return buildMap {
        for ((slot, entries) in slots) {
            val (series, season, number) = slot
            val current = entries.singleOrNull() ?: continue
            val next = slots[Triple(series, season, number + 1)]?.singleOrNull() ?: continue
            put(current.key, next.key)
        }
    }
}
