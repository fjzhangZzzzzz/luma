package io.github.luma

import org.json.JSONObject

internal enum class FeedbackReason(val key: String, val label: String) {
    CAST("cast", "演员"), STORY("story", "剧情"), THEME("theme", "题材"),
    QUALITY("quality", "画质"), SUBTITLES("subtitles", "字幕"), DUPLICATE("duplicate", "内容重复");

    fun toggle(current: String) = if (key == current) "" else key

    companion object {
        fun describe(key: String) = entries.firstOrNull { it.key == key }?.label
            ?: if (key.isBlank()) "评价原因" else "其他原因"

        // 只更新当前文件的评价原因，保留 Web 端并发写入的评分和收藏。
        fun request(id: String, key: String): JSONObject {
            require(key.isEmpty() || entries.any { it.key == key })
            return JSONObject().put("action", "reason-only").put("id", id).put("reason", key)
        }
    }
}
