package io.github.luma

internal enum class LibraryFilter(val label: String) {
    ALL("全部"), SUGGEST("推荐"), RESUME("继续观看"), FAVORITES("收藏"), LIKED("喜欢");

    fun matches(position: Double, duration: Double, favorite: Boolean, rating: String): Boolean = when (this) {
        ALL -> true
        SUGGEST -> !favorite && rating.isEmpty()
        RESUME -> position > 0 && (duration <= 0 || position < duration)
        FAVORITES -> favorite
        LIKED -> rating == "like"
    }
}
