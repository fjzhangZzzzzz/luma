package io.github.luma

import org.junit.Assert.*
import org.junit.Test

class VersionsTest {
    private fun file(id: String, workId: String, position: Long = 0) =
        MediaVersion(id, workId, "Orbit", "folder/$id.mkv", "Local", position)

    @Test fun groupsByExplicitWorkIdOnly() {
        val groups = versionGroups(listOf(
            file("b", "work"), file("a", "work"), file("c", "other"),
            file("d", ""), file("e", ""), file("f", " "), file("g", " "),
            file("h", "single"), file("h", "single")
        ))
        assertEquals(setOf("a", "b"), groups.keys)
        assertEquals(listOf("a", "b"), groups.getValue("b").map { it.id })
        assertSame(groups["a"], groups["b"])
    }

    @Test fun switchStartsAtZeroUnlessOwnResumeIsChosen() {
        val a = file("a", "work", 92000)
        val b = file("b", "work", 61000)
        val c = file("c", "work")
        val group = listOf(a, b, c)
        val choices = versionChoices(group, a.id)
        assertEquals(listOf("b", "b", "c"), choices.map { it.file.id })
        assertEquals(listOf(0L, 61000L, 0L), choices.map { it.startMs })
        assertTrue(choices[1].label.contains("1:01"))
        assertFalse(choices[1].label.contains("folder"))
        a.positionMs = 104000
        assertEquals(listOf(0L, 104000L, 0L), versionChoices(group, b.id).map { it.startMs })
        assertEquals(61000L, b.positionMs)
        assertEquals(5, versionChoices(group, null).size)
    }
}
