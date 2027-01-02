package io.github.luma

import java.text.Normalizer

internal class LibrarySearch(title: String, actors: List<String>, genres: List<String>, year: String) {
    private val fields = (listOf(title, year) + actors + genres).map(::normalize)

    fun matches(query: String): Boolean = matches(terms(query))

    fun matches(terms: List<String>): Boolean =
        terms.all { term -> fields.any { it.contains(term, ignoreCase = true) } }

    companion object {
        fun terms(query: String): List<String> = normalize(query).split(whitespace).filter { it.isNotEmpty() }

        private val whitespace = Regex("""[\s\p{Z}]+""")

        private fun normalize(text: String): String = Normalizer.normalize(text, Normalizer.Form.NFKC)
    }
}
