package io.github.luma

internal class MediaVersion(
    val id: String,
    val workId: String,
    val title: String,
    val name: String,
    val source: String,
    var positionMs: Long
) {
    val description = listOf(name.substringAfterLast('/').substringAfterLast('\\'), source)
        .filter { it.isNotBlank() }.joinToString(" · ").ifEmpty { title }
}

internal data class VersionChoice(val file: MediaVersion, val startMs: Long, val label: String)

// Index only explicit work IDs. Similar titles or filenames never imply interchangeability.
internal fun versionGroups(files: List<MediaVersion>): Map<String, List<MediaVersion>> = buildMap {
    for (group in files.filter { it.workId.isNotBlank() }.groupBy { it.workId }.values) {
        val sorted = group.distinctBy { it.id }.sortedWith(compareBy(MediaVersion::name, MediaVersion::id))
        if (sorted.size > 1) for (file in sorted) put(file.id, sorted)
    }
}

internal fun versionChoices(files: List<MediaVersion>, activeId: String?): List<VersionChoice> = buildList {
    files.forEachIndexed { index, file ->
        if (file.id == activeId) return@forEachIndexed
        val label = "版本 ${index + 1} · ${file.description}"
        add(VersionChoice(file, 0, "从头播放 · $label"))
        if (file.positionMs > 0) {
            val seconds = file.positionMs / 1000
            val time = "${seconds / 60}:${(seconds % 60).toString().padStart(2, '0')}"
            add(VersionChoice(file, file.positionMs, "续播此版本 $time · $label"))
        }
    }
}
