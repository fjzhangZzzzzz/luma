package io.github.luma

import android.app.Activity
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.View
import android.view.KeyEvent
import android.widget.*
import androidx.media3.common.C
import androidx.media3.common.TrackSelectionOverride
import androidx.media3.common.MediaItem
import androidx.media3.common.Player
import androidx.media3.datasource.DataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.ui.PlayerView
import org.json.JSONArray
import org.json.JSONObject
import java.util.concurrent.Executors

private const val SUBTITLE_REQUEST = 4102
private const val PAGE_SIZE = 24
private val MEDIA_ID = Regex("[a-f0-9]{64}")

private fun JSONObject.tags(key: String): List<String> {
    val values = optJSONArray(key) ?: return emptyList()
    return List(values.length()) { values.optString(it) }
}

private fun JSONObject.names(key: String): String {
    val values = optJSONArray(key) ?: return ""
    return (0 until minOf(values.length(), 100)).map { values.optString(it).trim() }
        .filter { it.isNotBlank() }.joinToString("、")
}

class Library : Activity() {
    @Volatile private var server: DeviceServer? = null
    private val television by lazy {
        resources.configuration.uiMode and android.content.res.Configuration.UI_MODE_TYPE_MASK ==
            android.content.res.Configuration.UI_MODE_TYPE_TELEVISION
    }
    private val session by lazy { android.util.AtomicFile(java.io.File(noBackupFilesDir, "device-session")) }
    private val images = Executors.newSingleThreadExecutor()
    @Volatile private var imagePage = 0
    private var reportedPage = -1
    private var selectedSeries: String? = null
    private var selectedSeason: Int? = null
    private lateinit var libraryActions: LinearLayout
    private var disconnectDialog: android.app.AlertDialog? = null
    private var episodeDialog: android.app.AlertDialog? = null
    private var reasonDialog: android.app.AlertDialog? = null
    private val worker = Executors.newSingleThreadExecutor()
    private val handler = Handler(Looper.getMainLooper())
    @Volatile private var token = ""
    private var player: ExoPlayer? = null
    private val progressRequests = ProgressRequests()
    private var syncProgress: (() -> Unit)? = null
    private var reloadOnResume = false
    private var foreground = false
    private var versions = emptyMap<String, List<MediaVersion>>()
    private var versionDialog: android.app.AlertDialog? = null
    private lateinit var switchVersion: Button
    private lateinit var nextEpisode: Button
    private var successors = emptyMap<String, Pair<String, String>>()
    private var query = ""
    private var filter = LibraryFilter.ALL
    private var firstHome = true
    private var playing = ""
    private var ignoreBackUntil = 0L
    private var resumePoint = 0L
    private var hasStarted = false
    private val checkpoints = PlaybackCheckpoints(
        schedule = { task, delay -> handler.postDelayed(task, delay) },
        cancel = { handler.removeCallbacks(it) },
        active = { foreground && player?.isPlaying == true },
        write = { save(periodic = true) }
    )
    private val linkWorker = Executors.newSingleThreadExecutor()
    private val playbackLink = PlaybackLink(
        schedule = { task, delay -> handler.postDelayed(task, delay) },
        cancel = { handler.removeCallbacks(it) },
        probe = { done ->
            val endpoint = checkNotNull(server)
            val bearer = token
            linkWorker.execute {
                val status = try {
                    val connection = endpoint.open("/api/v1/linked")
                    try {
                        connection.connectTimeout = 3000
                        connection.readTimeout = 3000
                        connection.setRequestProperty("Authorization", "Bearer $bearer")
                        connection.responseCode
                    } finally { connection.disconnect() }
                } catch (_: Exception) { null }
                handler.post { done(status) }
            }
        },
        revoked = { logout(true) }
    )
    private lateinit var list: LinearLayout
    private lateinit var note: TextView
    private lateinit var tracks: LinearLayout
    private var trackDialog: android.app.AlertDialog? = null
    private lateinit var screen: PlayerView
    private lateinit var scroll: ScrollView
    @Volatile private var epoch = 0

    private var grantNumber: Long? = null

    private fun confirmDisconnect() {
        if (disconnectDialog?.isShowing == true || player != null) return
        val ticket = epoch
        val identity = grantNumber?.let { "本机配对编号 #$it，可在网页端核对。\n\n" }.orEmpty()
        disconnectDialog = android.app.AlertDialog.Builder(this)
            .setTitle("退出本机并更换服务器？")
            .setMessage(identity + "本机会清除配对信息。下次连接需要重新配对，服务器上的收藏和播放进度会保留。")
            .setNegativeButton("取消", null)
            .setPositiveButton("退出本机") { _, _ ->
                if (ticket == epoch && player == null) logout()
            }
            .show().apply { getButton(android.app.AlertDialog.BUTTON_NEGATIVE).requestFocus() }
    }

    private fun logout(expired: Boolean = false) {
        ++epoch
        reasonDialog?.dismiss()
        episodeDialog?.dismiss()
        selectedSeries = null
        selectedSeason = null
        versionDialog?.dismiss()
        versions = emptyMap()
        successors = emptyMap()
        grantNumber = null
        session.delete()
        server = null
        token = ""
        if (player != null) {
            hasStarted = false
            closePlayer()
        }
        playing = ""
        query = ""
        filter = LibraryFilter.ALL
        firstHome = true
        configure()
        if (expired) note.text = "配对已失效，请重新连接"
    }

    private fun unauthorized(bearer: String) {
        runOnUiThread {
            if (!isDestroyed && bearer.isNotEmpty() && token == bearer) logout(true)
        }
    }

    private fun remember() {
        val endpoint = checkNotNull(server)
        val data = JSONObject().put("server", endpoint.origin).put("sha256", endpoint.pin)
            .put("token", token).toString().toByteArray()
        val out = session.startWrite()
        try {
            out.write(data)
            session.finishWrite(out)
        } catch (e: Exception) {
            session.failWrite(out)
            throw e
        }
    }

    private fun request(
        path: String,
        body: JSONObject? = null,
        onDeviceId: ((Long?) -> Unit)? = null
    ): String {
        val bearer = token
        val c = checkNotNull(server).open(path)
        try {
            val optional = path == "/api/v1/recommendations"
            c.connectTimeout = if (optional) 1500 else 4000
            c.readTimeout = if (optional) 1500 else 6000
            if (path == "/api/v1/pair") {
                c.requestMethod = "POST"
                c.setRequestProperty("X-Luma-Pair", "start")
            } else c.setRequestProperty("Authorization", "Bearer $bearer")
            if (body != null) {
                c.doOutput = true
                c.setRequestProperty("Content-Type", "application/json")
                c.outputStream.use { it.write(body.toString().toByteArray()) }
            }
            if (c.responseCode == 401 && path.endsWith("/linked")) return "pending"
            if (!optional && c.responseCode == 401 && path != "/api/v1/pair") unauthorized(bearer)
            check(c.responseCode in 200..299)
            onDeviceId?.invoke(parseDeviceId(c.getHeaderField("X-Luma-Device-ID")))
            return c.inputStream.bufferedReader().use { it.readText() }
        } finally { c.disconnect() }
    }

    private fun work(onFailure: (() -> Unit)? = null, task: () -> Unit) {
        val ticket = epoch
        worker.execute {
            try { task() } catch (e: Exception) {
                runOnUiThread {
                    if (ticket == epoch && !isDestroyed) {
                        if (onFailure != null) onFailure()
                        else if (e is javax.net.ssl.SSLException)
                            note.text = "安全连接失败，请核对服务器地址、证书有效期和 SHA-256 指纹"
                        else note.text = "请求失败，请检查服务连接或重新配对"
                    }
                }
            }
        }
    }

    private fun button(label: String, click: () -> Unit) = Button(this).apply {
        text = label
        isAllCaps = false
        setOnClickListener { click() }
    }

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        if (android.os.Build.VERSION.SDK_INT >= 33) {
            setRecentsScreenshotEnabled(false)
            onBackInvokedDispatcher.registerOnBackInvokedCallback(
                android.window.OnBackInvokedDispatcher.PRIORITY_DEFAULT
            ) {
                if (player != null) returnToLibrary()
                else if (android.os.SystemClock.uptimeMillis() >= ignoreBackUntil) finish()
            }
        }
        note = TextView(this).apply { textSize = if (television) 20f else 16f; maxLines = 3 }
        libraryActions = LinearLayout(this).apply {
            visibility = View.GONE
            addView(button(if (television) "刷新媒体库" else "刷新") { refresh() }.apply {
                id = R.id.refresh_library
                contentDescription = "刷新媒体库"
            })
            addView(button("设备") { confirmDisconnect() }.apply {
                id = R.id.disconnect_device
                contentDescription = "退出本机并更换服务器"
            })
        }
        list = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        scroll = ScrollView(this).apply { addView(list) }
        screen = PlayerView(this).apply { visibility = View.GONE }
        switchVersion = button("版本") { chooseVersion(playing) }
        nextEpisode = button("下一集") {
            successors[playing]?.let { (id, label) -> playLatest(id, label) }
        }
        tracks = LinearLayout(this).apply {
            visibility = View.GONE
            addView(button("音轨") { chooseTrack(C.TRACK_TYPE_AUDIO) })
            addView(button("字幕") { chooseTrack(C.TRACK_TYPE_TEXT) })
            addView(switchVersion)
            addView(nextEpisode)
            addView(button("返回片库") { returnToLibrary() })
            if (!television) for (i in 0 until childCount)
                getChildAt(i).layoutParams = LinearLayout.LayoutParams(0, -2, 1f)
        }
        setContentView(LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(0xff101620.toInt())
            fitsSystemWindows = true
            val inset = ((if (television) 24 else 12) * resources.displayMetrics.density).toInt()
            setPadding(inset, inset, inset, inset)
            addView(LinearLayout(this@Library).apply {
                gravity = android.view.Gravity.CENTER_VERTICAL
                addView(note, LinearLayout.LayoutParams(0, -2, 1f))
                addView(libraryActions)
            })
            addView(tracks)
            addView(scroll, LinearLayout.LayoutParams(-1, 0, 1f))
            addView(screen, LinearLayout.LayoutParams(-1, 0, 1f))
        })
        if (opensConfiguration(intent)) {
            configure()
            return
        }
        val saved = runCatching { JSONObject(session.readFully().decodeToString()) }.getOrNull()
        val savedServer = saved?.let {
            runCatching { DeviceServer(it.getString("server"), if (it.has("sha256")) it.getString("sha256") else "") }
                .getOrNull()
        }
        if (savedServer != null && !saved.optString("token").isNullOrBlank()) {
            server = savedServer
            token = saved.getString("token")
            refresh()
        } else if (BuildConfig.DEBUG && saved == null) connect(DeviceServer(BuildConfig.ADB_ORIGIN))
        else configure()
    }

    override fun onNewIntent(intent: android.content.Intent) {
        super.onNewIntent(intent)
        if (opensConfiguration(intent)) {
            if (player != null) closePlayer()
            reasonDialog?.dismiss()
            configure()
        }
    }

    private fun configure() {
        disconnectDialog?.dismiss()
        libraryActions.visibility = View.GONE
        window.addFlags(android.view.WindowManager.LayoutParams.FLAG_SECURE)
        syncProgress = null
        reloadOnResume = false
        ++epoch
        list.removeAllViews()
        note.text = "Luma · 连接家庭影院"
        val prefs = getPreferences(MODE_PRIVATE)
        val address = EditText(this).apply {
            isSaveEnabled = false
            id = R.id.server_address
            contentDescription = "服务器地址"
            hint = "服务器地址或粘贴 LUMA1 连接信息"
            inputType = android.text.InputType.TYPE_CLASS_TEXT or android.text.InputType.TYPE_TEXT_VARIATION_URI
            setSingleLine()
            setText(prefs.getString("server", ""))
            setSelection(text.length)
        }
        val fingerprint = EditText(this).apply {
            id = R.id.certificate_sha256
            contentDescription = "服务器证书 SHA-256 指纹"
            hint = "可选 · 64 位十六进制 SHA-256"
            inputType = android.text.InputType.TYPE_CLASS_TEXT or android.text.InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
            setHorizontallyScrolling(false)
            isSaveEnabled = false
        }
        address.addTextChangedListener(object : android.text.TextWatcher {
            override fun beforeTextChanged(s: CharSequence, start: Int, count: Int, after: Int) {}
            override fun onTextChanged(s: CharSequence, start: Int, before: Int, count: Int) {}
            override fun afterTextChanged(s: android.text.Editable) {
                val setup = parseDeviceSetup(s.toString()) ?: return
                s.replace(0, s.length, setup.origin)
                fingerprint.setText(setup.pin)
            }
        })
        list.addView(address)
        list.addView(fingerprint)
        list.addView(TextView(this).apply {
            text = "仅在可信家庭网络使用 http://私网IPv4:端口，配对、令牌和播放内容均为明文。HTTPS 默认使用系统信任，自签证书请从可信渠道核对并粘贴指纹。最多可配对 8 台设备。"
        })
        list.addView(button("获取配对码") {
            val endpoint = serverOrigin(address.text.toString())
            val pin = fingerprint.text.toString().trim()
            if (endpoint == null) {
                address.error = "请输入 HTTPS 根地址或 http://私网IPv4:端口"
                address.requestFocus()
            } else if (endpoint.startsWith("http://") && pin.isNotEmpty()) {
                fingerprint.error = "HTTP 不支持证书指纹，请使用 HTTPS 或清空指纹"
                fingerprint.requestFocus()
            } else if (!validPin(pin)) {
                fingerprint.error = "请输入 64 位十六进制证书指纹，不含冒号或空格"
                fingerprint.requestFocus()
            } else {
                prefs.edit().putString("server", endpoint).apply()
                connect(DeviceServer(endpoint, pin))
            }
        }.apply { id = R.id.pair_device })
        if (BuildConfig.DEBUG) list.addView(button("ADB 回环测试") { connect(DeviceServer(BuildConfig.ADB_ORIGIN)) })
    }

    private fun connect(endpoint: DeviceServer) {
        window.addFlags(android.view.WindowManager.LayoutParams.FLAG_SECURE)
        val ticket = ++epoch
        list.removeAllViews()
        list.addView(button("重新连接") { connect(endpoint) })
        list.addView(button("更换服务器") { configure() }.apply { id = R.id.change_server })
        note.text = "Luma · 正在连接"
        work {
            if (ticket != epoch) return@work
            // Queue the origin change behind all pending requests for the previous server.
            token = ""
            server = endpoint
            val response = JSONObject(request("/api/v1/pair"))
            val code = response.getString("code")
            check(code.matches(Regex("[0-9]{6}")))
            if (ticket != epoch) return@work
            token = response.getString("token")
            runOnUiThread {
                if (ticket == epoch) note.text = "在电脑端 Luma 点击连接设备，输入  " + code
            }
            poll(ticket, 58)
        }
    }

    private fun poll(ticket: Int, left: Int) {
        handler.postDelayed({
            if (ticket != epoch || isDestroyed) return@postDelayed
            if (left == 0) { note.text = "配对码已过期，请重新连接"; return@postDelayed }
            work {
                if (request("/api/v1/linked") == "pending") poll(ticket, left - 1)
                else runOnUiThread {
                    if (ticket == epoch && !isDestroyed) {
                        if (runCatching { remember() }.isFailure)
                            Toast.makeText(this, "配对仅本次有效，无法保存到设备", Toast.LENGTH_LONG).show()
                        refresh()
                    }
                }
            }
        }, 2000)
    }

    private fun poster(item: JSONObject, ticket: Int): ImageView? {
        val path = item.optString("poster")
        val id = item.getString("id")
        if (posterPath(id, path) == null) return null
        val view = ImageView(this).apply {
            scaleType = ImageView.ScaleType.CENTER_CROP
            setBackgroundColor(0xff1f2a39.toInt())
        }
        val endpoint = checkNotNull(server)
        val bearer = token
        val page = imagePage
        images.execute {
            if (ticket != epoch || page != imagePage) return@execute
            val bitmap = try {
                loadPoster(endpoint, id, path, bearer) { unauthorized(bearer) }
            } catch (_: Exception) { null }
            runOnUiThread {
                if (ticket == epoch && page == imagePage && !isDestroyed) {
                    if (reportedPage != page) {
                        reportedPage = page
                        PlaybackChecks.poster(bitmap != null)
                    }
                    if (bitmap == null) view.visibility = View.GONE else view.setImageBitmap(bitmap)
                }
            }
        }
        return view
    }

    private fun refresh() {
        syncProgress = null
        val ticket = ++epoch
        note.text = "Luma · 媒体库"
        // Keep the last pairing frame protected until the library has drawn.
        note.postOnAnimation {
            note.postOnAnimation {
                if (ticket == epoch && !isDestroyed) window.clearFlags(android.view.WindowManager.LayoutParams.FLAG_SECURE)
            }
        }
        list.removeAllViews()
        libraryActions.visibility = View.VISIBLE
        note.text = "正在刷新媒体库…"
        work {
            var deviceId: Long? = null
            val rows = JSONArray(request("/api/v1/library") { deviceId = it })
            val states = JSONObject(request("/api/v1/state"))
            val items = (0 until rows.length()).mapNotNull { rows.optJSONObject(it) }
                .filter { it.optString("id").matches(MEDIA_ID) && states.optJSONObject(it.getString("id")) != null }
            fun nameOf(item: JSONObject) = item.optString("title").ifBlank { item.optString("name", "未命名") }
            val byId = items.associateBy { it.getString("id") }
            val episodes = byId.filterValues { it.optString("series").isNotBlank() }.mapValues { (_, item) ->
                Episode(item.getString("series").trim(), item.optInt("season"), item.optInt("episode"), nameOf(item))
            }
            val nextById = nextEpisodes(episodes.filterKeys { id ->
                byId.getValue(id).optString("stream") == "/api/v1/media/$id"
            }).mapValues { (_, id) -> id to episodes.getValue(id).label }
            val shows = episodes.values.groupBy { it.series }.mapValues { (_, list) ->
                list.map { it.season }.distinct().sorted()
            }.toSortedMap()
            fun titleOf(item: JSONObject) = episodes[item.getString("id")]?.label ?: nameOf(item)
            val grouped = versionGroups(items.mapNotNull { item ->
                val workId = item.opt("workId") as? String ?: return@mapNotNull null
                val id = item.getString("id")
                val position = states.getJSONObject(id).optDouble("t", 0.0)
                MediaVersion(id, workId, titleOf(item), item.optString("name"), item.optString("source"),
                    (position * 1000).toLong().coerceAtLeast(0))
            })
            // Only the serial worker reads or changes this profile.
            val profile = items.map { item ->
                val id = item.getString("id")
                val state = states.getJSONObject(id)
                PreferenceItem(id, titleOf(item), item.tags("actors"), item.tags("genres"),
                    state.optBoolean("favorite"), state.optString("rating"), state.optString("reason"),
                    recommendationExcluded = item.opt("recommendationExcluded") == true,
                    plot = item.opt("plot") as? String ?: "")
            }.associateByTo(linkedMapOf()) { it.id }
            val searchIndex = profile.mapValues { (_, item) ->
                LibrarySearch(item.title, item.actors, item.genres, byId.getValue(item.id).optString("year"))
            }
            fun rank() = recommendations(profile) { request("/api/v1/recommendations") }
            var ranked = rank()
            runOnUiThread {
                if (ticket != epoch || isDestroyed) return@runOnUiThread
                grantNumber = deviceId
                versions = grouped
                successors = nextById
                if (firstHome && ranked.isNotEmpty()) filter = LibraryFilter.SUGGEST
                firstHome = false
                if (selectedSeries?.let { it !in shows } == true) selectedSeries = null
                if (selectedSeason !in selectedSeries?.let { shows[it] }.orEmpty()) selectedSeason = null
                if (shows.isEmpty() && filter == LibraryFilter.SERIES) filter = LibraryFilter.ALL
                val hint = "Luma · ${rows.length()} 部 · 再按已选评价可撤销"
                note.text = hint
                val restore = playing
                playing = ""
                val search = EditText(this).apply {
                    id = R.id.library_search
                    this.hint = "片名、演员、题材、年份"
                    setSingleLine()
                    setText(query)
                    imeOptions = android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH
                }
                val results = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
                // Keep the last title's reason editable after a vote removes it from this filter.
                val followUp = Button(this).apply {
                    visibility = View.GONE
                    isAllCaps = false
                }
                var visiblePage = 0
                val tabs = LinearLayout(this)
                val options = LibraryFilter.entries.filter { it != LibraryFilter.SERIES || shows.isNotEmpty() }
                fun page(number: Int, focusId: String = "") {
                    imagePage++
                    results.removeAllViews()
                    if (filter == LibraryFilter.SERIES) {
                        val selectors = LinearLayout(this)
                        val choices = shows.keys.toList()
                        selectors.addView(button(selectedSeries ?: "全部剧集") {
                            episodeDialog = android.app.AlertDialog.Builder(this)
                                .setTitle("选择剧集")
                                .setItems((listOf("全部剧集") + choices).toTypedArray()) { _, index ->
                                    selectedSeries = choices.getOrNull(index - 1)
                                    selectedSeason = null
                                    page(0)
                                }.show()
                        }, LinearLayout.LayoutParams(0, -2, 1f))
                        val seasons = selectedSeries?.let { shows[it] }.orEmpty()
                        fun seasonLabel(n: Int) = if (n > 0) "第 $n 季" else "特别篇或未分季"
                        if (seasons.isNotEmpty()) selectors.addView(button(selectedSeason?.let(::seasonLabel) ?: "全部季") {
                            episodeDialog = android.app.AlertDialog.Builder(this)
                                .setTitle("选择季")
                                .setItems((listOf("全部季") + seasons.map(::seasonLabel)).toTypedArray()) { _, index ->
                                    selectedSeason = seasons.getOrNull(index - 1)
                                    page(0)
                                }.show()
                        })
                        results.addView(selectors)
                    }
                    val terms = LibrarySearch.terms(query)
                    val matching = items.filter { item ->
                        val state = states.getJSONObject(item.getString("id"))
                        searchIndex.getValue(item.getString("id")).matches(terms) &&
                            filter.matches(state.optDouble("t", 0.0), state.optDouble("d", 0.0),
                                state.optBoolean("favorite"), state.optString("rating"))
                    }
                    val picks = if (filter == LibraryFilter.SUGGEST)
                        ranked.filter { searchIndex[it.id]?.matches(terms) == true }.take(12)
                    else emptyList()
                    val filtered = when (filter) {
                        LibraryFilter.RESUME -> matching.sortedByDescending { states.getJSONObject(it.getString("id")).optLong("at") }
                        LibraryFilter.SUGGEST -> picks.mapNotNull { byId[it.id] }
                        LibraryFilter.SERIES -> matching.filter { item ->
                            episodes[item.getString("id")]?.matches(selectedSeries, selectedSeason) == true
                        }.sortedWith(compareBy(Episode.order) { episodes.getValue(it.getString("id")) })
                        else -> matching
                    }
                    if (picks.isNotEmpty()) results.addView(TextView(this).apply {
                        text = "为你推荐 · 根据收藏和评价"
                    })
                    val focusIndex = filtered.indexOfFirst { it.optString("id") == focusId }
                    val pages = (filtered.size + PAGE_SIZE - 1) / PAGE_SIZE
                    val current = if (focusIndex >= 0) focusIndex / PAGE_SIZE
                        else number.coerceIn(0, maxOf(0, pages - 1))
                    visiblePage = current
                    if (filtered.isEmpty()) {
                        results.addView(TextView(this).apply {
                            text = if (filter == LibraryFilter.SUGGEST && query.isBlank())
                                "暂无推荐。收藏或喜欢作品后，可在这里查看相同演员或题材的作品。"
                            else "当前分类没有匹配的作品"
                        })
                        if (query.isNotBlank() && filter != LibraryFilter.ALL) {
                            results.addView(button("在全部作品中搜索") {
                                tabs.getChildAt(options.indexOf(LibraryFilter.ALL)).performClick()
                            })
                        }
                        return
                    }
                    if (pages > 1) results.addView(LinearLayout(this).apply {
                        addView(button("上一页") { page(current - 1) }.apply { isEnabled = current > 0 })
                        addView(TextView(context).apply { text = "  ${current + 1} / $pages  " })
                        addView(button("下一页") { page(current + 1) }.apply { isEnabled = current + 1 < pages })
                    })
                    for (x in filtered.drop(current * PAGE_SIZE).take(PAGE_SIZE)) {
                        val id = x.getString("id")
                        val s = states.getJSONObject(id)
                        val title = titleOf(x)
                        val pos = s.optDouble("t", 0.0)
                        var fav = s.optBoolean("favorite")
                        var rating = s.optString("rating")
                        var reason = s.optString("reason")
                        var saving = false
                        val row = LinearLayout(this).apply {
                            tag = id
                            if (!television) orientation = LinearLayout.VERTICAL
                        }
                        val why = picks.firstOrNull { it.id == id }?.reasons?.joinToString(" / ")?.ifBlank { null }
                        val label = (if (pos > 0) "续播 ${pos.toInt()}s · " else "播放 · ") + title
                        val start = button(if (why == null) label else "$label\n$why") {
                            playLatest(id, title)
                        }
                        if (television) {
                            val density = resources.displayMetrics.density
                            poster(x, ticket)?.let { row.addView(it, (36 * density).toInt(), (54 * density).toInt()) }
                            row.addView(start, LinearLayout.LayoutParams(0, -2, 1f))
                        }
                        val reasonButton = Button(this)
                        if (!television) {
                            val header = LinearLayout(this)
                            val density = resources.displayMetrics.density
                            poster(x, ticket)?.let { header.addView(it, (80 * density).toInt(), (120 * density).toInt()) }
                            val text = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
                            text.addView(start, LinearLayout.LayoutParams(-1, -2))
                            val facts = listOf(x.optString("year"), x.names("genres"))
                                .filter { it.isNotBlank() }.joinToString(" · ")
                            if (facts.isNotBlank()) text.addView(TextView(this).apply {
                                this.text = facts
                                maxLines = 2
                            })
                            val detail = TextView(this).apply {
                                visibility = View.GONE
                                val actors = x.names("actors").ifBlank { "暂无演员信息" }
                                val plot = x.optString("plot").ifBlank { "暂无简介" }
                                this.text = "演员 · $actors\n\n$plot"
                                setPadding(8, 12, 8, 16)
                            }
                            val more = Button(this).apply {
                                this.text = "详情"
                                setOnClickListener {
                                    val expand = detail.visibility != View.VISIBLE
                                    detail.visibility = if (expand) View.VISIBLE else View.GONE
                                    this.text = if (expand) "收起" else "详情"
                                }
                            }
                            text.addView(LinearLayout(this).apply {
                                addView(more, LinearLayout.LayoutParams(0, -2, 1f))
                                addView(reasonButton, LinearLayout.LayoutParams(0, -2, 2f))
                            })
                            header.addView(text, LinearLayout.LayoutParams(0, -2, 1f))
                            row.addView(header)
                            row.addView(detail)
                        }
                        versions[id]?.let { group ->
                            val current = group.indexOfFirst { it.id == id }
                            val caption = "版本 ${current + 1}/${group.size}"
                            val description = group[current].description
                            row.addView(button(if (television) caption else "$caption · $description") {
                                chooseVersion(id)
                            })
                        }
                        val favorite = Button(this)
                        val like = Button(this)
                        val dislike = Button(this)
                        fun render() {
                            val reasonLabel = FeedbackReason.describe(reason)
                            reasonButton.text = if (reason.isEmpty()) reasonLabel else "原因 · $reasonLabel"
                            reasonButton.contentDescription = "$title · ${reasonButton.text}"
                            favorite.text = if (fav) "★ 已收藏" else "☆ 收藏"
                            like.text = if (rating == "like") "✓ 喜欢" else "喜欢"
                            dislike.text = if (rating == "dislike") "✓ 不喜欢" else "不喜欢"
                        }
                        fun update(action: String, choice: String = "") {
                            if (saving) return
                            val next = if (choice == rating) "" else choice
                            val body = if (action == "reason-only") FeedbackReason.request(id, choice)
                                else JSONObject().put("id", id).put("action", action).apply {
                                    if (action == "favorite") put("favorite", !fav) else put("rating", next)
                                }
                            saving = true
                            note.text = "正在保存 · $title"
                            work(onFailure = {
                                saving = false
                                note.text = "保存未确认，请刷新媒体库后重试 · $title"
                            }) {
                                request("/api/v1/state", body)
                                val before = profile.getValue(id)
                                profile[id] = when (action) {
                                    "favorite" -> before.copy(favorite = body.getBoolean("favorite"))
                                    "reason-only" -> before.copy(reason = choice)
                                    else -> before.copy(rating = next)
                                }
                                if (action == "favorite") grouped[id]?.forEach { file ->
                                    profile[file.id] = profile.getValue(file.id).copy(favorite = body.getBoolean("favorite"))
                                }
                                val updated = rank()
                                runOnUiThread saved@{
                                    if (ticket != epoch || isDestroyed) return@saved
                                    saving = false
                                    when (action) {
                                        "favorite" -> fav = !fav
                                        "reason-only" -> reason = choice
                                        else -> rating = next
                                    }
                                    when (action) {
                                        "favorite" -> {
                                            s.put("favorite", fav)
                                            grouped[id]?.forEach { states.getJSONObject(it.id).put("favorite", fav) }
                                        }
                                        "reason-only" -> s.put("reason", reason)
                                        else -> s.put("rating", rating)
                                    }
                                    ranked = updated
                                    val removed = row.isAttachedToWindow &&
                                        !filter.matches(pos, s.optDouble("d", 0.0), fav, rating)
                                    val prompt = removed && action == "rating-only" && rating.isNotEmpty()
                                    val editingPrompt = action == "reason-only" && followUp.tag == id
                                    if (prompt || editingPrompt) {
                                        val label = if (reason.isEmpty()) "补充评价原因" else "修改原因 · ${FeedbackReason.describe(reason)}"
                                        followUp.text = "$label · $title"
                                        followUp.tag = id
                                        followUp.visibility = View.VISIBLE
                                        followUp.setOnClickListener { reasonButton.performClick() }
                                    }
                                    if ((action == "favorite" && grouped.containsKey(id)) || filter == LibraryFilter.SUGGEST || removed)
                                        page(current, if (action == "reason-only") id else "")
                                    else render()
                                    if (television && (prompt || editingPrompt)) followUp.requestFocus()
                                    note.text = if (action != "reason-only") hint
                                        else if (reason.isEmpty()) "已清除评价原因 · $title"
                                        else "已保存原因 · ${FeedbackReason.describe(reason)} · $title"
                                }
                            }
                        }
                        reasonButton.setOnClickListener {
                            if (saving || ticket != epoch) return@setOnClickListener
                            val options = FeedbackReason.entries
                            val builder = android.app.AlertDialog.Builder(this)
                                .setTitle("评价原因 · $title")
                                .setSingleChoiceItems(options.map { it.label }.toTypedArray(), options.indexOfFirst { it.key == reason }) { dialog, i ->
                                    if (ticket == epoch) update("reason-only", options[i].toggle(reason))
                                    dialog.dismiss()
                                }
                                .setNegativeButton("取消", null)
                            if (reason.isNotEmpty()) builder.setNeutralButton("清除原因") { _, _ ->
                                if (ticket == epoch) update("reason-only", "")
                            }
                            reasonDialog = builder.show()
                        }
                        favorite.setOnClickListener { update("favorite") }
                        like.setOnClickListener { update("rating-only", "like") }
                        dislike.setOnClickListener { update("rating-only", "dislike") }
                        render()
                        val actions = if (television) row else LinearLayout(this).also { row.addView(it) }
                        for (control in listOf(favorite, like, dislike)) {
                            if (television) actions.addView(control)
                            else actions.addView(control, LinearLayout.LayoutParams(0, -2, 1f))
                        }
                        if (television) row.addView(reasonButton)
                        results.addView(row)
                        if (id == focusId) start.requestFocus()
                    }
                    if (focusIndex < 0) scroll.scrollTo(0, 0)
                }
                syncProgress = sync@{
                    if (!foreground || player != null || ticket != epoch) return@sync
                    val serial = progressRequests.next()
                    work(onFailure = {
                        if (progressRequests.current(serial)) note.text = "进度同步失败，已保留原列表。请重新选择继续观看重试"
                    }) {
                        if (ticket != epoch || !progressRequests.current(serial)) return@work
                        val latest = JSONObject(request("/api/v1/state"))
                        val positions = byId.keys.mapNotNull { id ->
                            latest.optJSONObject(id)?.let { id to PlaybackProgress.read(it) }
                        }
                        check(positions.size == byId.size)
                        runOnUiThread syncResult@{
                            if (ticket != epoch || !foreground || player != null || isDestroyed ||
                                !progressRequests.current(serial)) return@syncResult
                            var changed = false
                            for ((id, progress) in positions) {
                                if (progress.mergeInto(states.getJSONObject(id))) {
                                    grouped[id]?.first { it.id == id }?.positionMs = progress.positionMs
                                    changed = true
                                }
                            }
                            if (changed) {
                                val focus = (0 until results.childCount).map { results.getChildAt(it) }
                                    .firstOrNull { it.hasFocus() }?.tag as? String
                                val offset = scroll.scrollY
                                page(visiblePage, focus.orEmpty())
                                if (focus == null) scroll.scrollTo(0, offset)
                            }
                            note.text = hint
                        }
                    }
                }
                fun find() {
                    followUp.visibility = View.GONE
                    followUp.tag = null
                    followUp.setOnClickListener(null)
                    progressRequests.cancel()
                    query = search.text.toString().trim()
                    page(0)
                    getSystemService(android.view.inputmethod.InputMethodManager::class.java)
                        .hideSoftInputFromWindow(search.windowToken, 0)
                }
                search.setOnEditorActionListener { _, _, _ -> find(); true }
                fun markFilter() {
                    options.forEachIndexed { i, option ->
                        val control = tabs.getChildAt(i) as Button
                        control.text = if (filter == option) "✓ ${option.label}" else option.label
                    }
                }
                options.forEach { option ->
                    val tab = button(option.label) {
                        filter = option
                        markFilter()
                        find()
                        if (option == LibraryFilter.RESUME) syncProgress?.invoke()
                    }
                    if (!television) {
                        tab.textSize = 13f
                        tab.setPadding(2, 0, 2, 0)
                    }
                    tabs.addView(tab, LinearLayout.LayoutParams(0, -2,
                        if (option == LibraryFilter.RESUME) 1.6f else 1f))
                }
                markFilter()
                list.addView(tabs)
                list.addView(LinearLayout(this).apply {
                    addView(search, LinearLayout.LayoutParams(0, -2, 1f))
                    addView(button("搜索") { find() })
                    addView(button("清空") { search.setText(""); find() })
                })
                list.addView(followUp)
                list.addView(results)
                page(0, restore)
                if (television && restore.isEmpty()) tabs.getChildAt(filter.ordinal).requestFocus()
            }
        }
    }

    private class SubtitlePick(val owner: ExoPlayer, val resume: Boolean) {
        var awaitingDocument = true
    }
    private var resumeAfterPick = false
    private var picking: SubtitlePick? = null
    private var localSubtitle = false
    private var selectLocal = false
    private var videoSource: (() -> androidx.media3.exoplayer.source.MediaSource)? = null
    private val subtitleReader = Executors.newSingleThreadExecutor()

    @Suppress("DEPRECATION")
    private fun pickSubtitle(p: ExoPlayer) {
        if (picking != null) return
        val intent = android.content.Intent(android.content.Intent.ACTION_OPEN_DOCUMENT)
            .addCategory(android.content.Intent.CATEGORY_OPENABLE)
            .putExtra(android.content.Intent.EXTRA_LOCAL_ONLY, true)
            .setType("*/*") // Providers often report SRT as application/octet-stream.
        // Some TV images resolve OPEN_DOCUMENT to a system placeholder.
        if (intent.resolveActivity(packageManager)?.packageName == "com.android.tv.frameworkpackagestubs") {
            Toast.makeText(this, "此电视没有可用的文件选择器，请选择内嵌字幕", Toast.LENGTH_LONG).show()
            return
        }
        val pick = SubtitlePick(p, p.playWhenReady)
        picking = pick
        p.pause()
        try {
            startActivityForResult(intent, SUBTITLE_REQUEST)
        } catch (_: RuntimeException) {
            finishPick(pick, null, "此设备没有可用的文件选择器")
        }
    }

    @Deprecated("Activity result")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: android.content.Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != SUBTITLE_REQUEST) return
        val pick = picking ?: return
        pick.awaitingDocument = false
        val uri = data?.data
        if (resultCode != RESULT_OK || uri?.scheme != "content") {
            finishPick(pick, null, if (resultCode == RESULT_OK) "无法打开此文件" else null)
            return
        }
        subtitleReader.execute {
            val subtitle = try {
                checkNotNull(contentResolver.openInputStream(uri)).use { readSubtitle(it) }
                    .also { it.validate() }
            } catch (_: Exception) { null }
            runOnUiThread {
                finishPick(pick, subtitle, if (subtitle == null) "请选用可读取的 UTF-8 SRT 或 VTT 字幕（最多 2 MiB）" else null)
            }
        }
    }

    private fun finishPick(pick: SubtitlePick, subtitle: LocalSubtitle?, error: String?) {
        if (isDestroyed || picking !== pick || player !== pick.owner) return
        picking = null
        if (error != null) Toast.makeText(this, error, Toast.LENGTH_LONG).show()
        if (subtitle != null) changeSubtitle(pick.owner, subtitle)
        if (pick.resume) {
            if (foreground) pick.owner.play() else resumeAfterPick = true
        }
    }

    private fun changeSubtitle(p: ExoPlayer, subtitle: LocalSubtitle?) {
        val position = p.currentPosition
        if (!p.isCurrentMediaItemSeekable && position > 0) {
            Toast.makeText(this, "当前媒体无法跳转，已保留原字幕和进度", Toast.LENGTH_LONG).show()
            return
        }
        val video = videoSource?.invoke() ?: return
        localSubtitle = subtitle != null
        selectLocal = localSubtitle
        p.trackSelectionParameters = p.trackSelectionParameters.buildUpon()
            .clearOverridesOfType(C.TRACK_TYPE_TEXT).setTrackTypeDisabled(C.TRACK_TYPE_TEXT, false).build()
        p.setMediaSource(subtitle?.merge(video) ?: video, position)
        p.prepare()
    }

    private fun chooseTrack(type: Int) {
        val p = player ?: return
        val text = type == C.TRACK_TYPE_TEXT
        val labels = mutableListOf("自动")
        val choices = mutableListOf<TrackSelectionOverride?>(null)
        if (text) {
            labels.add("关闭字幕")
            choices.add(null)
        }
        var selected = if (text && type in p.trackSelectionParameters.disabledTrackTypes) 1 else 0
        var found = false
        for (group in p.currentTracks.groups.filter { it.type == type }) {
            for (index in 0 until group.length) {
                found = true
                if (!group.isTrackSupported(index)) continue
                val format = group.getTrackFormat(index)
                val name = listOfNotNull(format.label, format.language, format.sampleMimeType)
                    .distinct().joinToString(" · ")
                if (group.isTrackSelected(index)) selected = choices.size
                labels.add("${choices.size + (if (text) -1 else 0)} · $name")
                choices.add(TrackSelectionOverride(group.mediaTrackGroup, index))
            }
        }
        val title = if (text) "字幕" else "音轨"
        val load = labels.size
        if (text) {
            labels.add(if (localSubtitle) "更换本地字幕 · SRT / VTT" else "加载本地字幕 · SRT / VTT")
            if (localSubtitle) labels.add("移除本地字幕")
        }
        if (!text && choices.none { it != null }) {
            val message = if (found) "设备不支持此片的$title" else "未检测到$title"
            Toast.makeText(this, message, Toast.LENGTH_SHORT).show()
            return
        }
        trackDialog = android.app.AlertDialog.Builder(this)
            .setTitle(title)
            .setSingleChoiceItems(labels.toTypedArray(), selected) { dialog, position ->
                if (player === p && position >= load) {
                    if (position == load) pickSubtitle(p) else changeSubtitle(p, null)
                } else if (player === p) {
                    if (text) selectLocal = false
                    val params = p.trackSelectionParameters.buildUpon()
                        .clearOverridesOfType(type)
                        .setTrackTypeDisabled(type, text && position == 1)
                    choices[position]?.let { params.setOverrideForType(it) }
                    p.trackSelectionParameters = params.build()
                }
                dialog.dismiss()
            }
            .setNegativeButton("取消", null)
            .show()
    }

    private fun chooseVersion(id: String) {
        val group = versions[id] ?: return
        val ticket = epoch
        val active = player?.let { playing }
        val choices = versionChoices(group, active)
        val current = group.indexOfFirst { it.id == id }
        versionDialog = android.app.AlertDialog.Builder(this)
            .setTitle("选择版本 · 当前 ${current + 1}/${group.size}")
            .setItems(choices.map { it.label }.toTypedArray()) { dialog, index ->
                dialog.dismiss()
                if (ticket == epoch) {
                    val choice = choices[index]
                    if (choice.startMs > 0) playLatest(choice.file.id, choice.file.title)
                    else {
                        if (player != null) closePlayer()
                        play(choice.file.id, choice.file.title, 0)
                    }
                }
            }
            .setNegativeButton("取消", null)
            .show()
    }

    private fun playLatest(id: String, title: String) {
        val ticket = epoch
        val serial = progressRequests.next()
        val previous = player
        if (previous == null) note.text = "正在核对播放进度"
        work(onFailure = {
            if (progressRequests.current(serial) && foreground) {
                val message = "无法确认最新进度，请检查连接后重试"
                if (previous == null) note.text = message
                else Toast.makeText(this, message, Toast.LENGTH_LONG).show()
            }
        }) {
            if (ticket != epoch || !progressRequests.current(serial)) return@work
            val position = PlaybackProgress.read(JSONObject(request("/api/v1/state")).getJSONObject(id))
            runOnUiThread {
                if (ticket != epoch || !foreground || isDestroyed || player !== previous ||
                    !progressRequests.current(serial)) return@runOnUiThread
                if (previous != null) closePlayer()
                play(id, title, position.positionMs)
            }
        }
    }

    private fun play(id: String, title: String, pos: Long) {
        if (!id.matches(MEDIA_ID)) return
        epoch++
        syncProgress = null
        playing = id
        resumePoint = pos
        hasStarted = false
        val group = versions[id]
        val next = successors[id]
        nextEpisode.visibility = if (next == null) View.GONE else View.VISIBLE
        nextEpisode.contentDescription = next?.let { "下一集 · ${it.second}" }
        switchVersion.visibility = if (group == null) View.GONE else View.VISIBLE
        note.text = if (group == null) title else {
            val current = group.indexOfFirst { it.id == id }
            "$title · 版本 ${current + 1}/${group.size} · ${group[current].description}"
        }
        tracks.visibility = View.VISIBLE
        screen.visibility = View.VISIBLE
        libraryActions.visibility = View.GONE
        scroll.visibility = View.GONE
        val endpoint = checkNotNull(server)
        val mediaPath = "/api/v1/media/$id"
        val mediaUrl = endpoint.origin + mediaPath
        val bearer = token
        val timings = StreamTimings()
        val http = DataSource.Factory { MediaStream(endpoint, mediaPath, bearer, timings) { unauthorized(bearer) } }
        val sources = DefaultMediaSourceFactory(http).experimentalParseSubtitlesDuringExtraction(false)
        videoSource = { sources.createMediaSource(MediaItem.fromUri(mediaUrl)) }
        val p = ExoPlayer.Builder(this, playbackRenderers()).setMediaSourceFactory(sources).build()
        p.trackSelectionParameters = p.trackSelectionParameters.buildUpon()
            .setPreferredTextLanguages("zh", "zho", "chi").build()
        player = p
        screen.player = p
        screen.requestFocus()
        p.addListener(object : Player.Listener {
            override fun onTracksChanged(tracks: androidx.media3.common.Tracks) {
                if (player !== p || !selectLocal) return
                val group = tracks.groups.firstOrNull {
                    it.type == C.TRACK_TYPE_TEXT && it.getTrackFormat(0).id?.endsWith(LOCAL_TRACK) == true
                } ?: return
                selectLocal = false
                p.trackSelectionParameters = p.trackSelectionParameters.buildUpon()
                    .setOverrideForType(TrackSelectionOverride(group.mediaTrackGroup, 0)).build()
            }
            override fun onPlayerError(error: androidx.media3.common.PlaybackException) {
                if (player !== p) return
                checkpoints.stop()
                note.text = playbackFailure(error)
            }
            override fun onPlaybackStateChanged(state: Int) {
                if (player !== p) return
                if (state == Player.STATE_READY && !p.isCurrentMediaItemSeekable && pos > 0) {
                    note.text = "此文件无法跳转，从头播放 · 已保留原进度"
                }
                if (state == Player.STATE_ENDED) {
                    save()
                    if (television && nextEpisode.visibility == View.VISIBLE) nextEpisode.requestFocus()
                }
            }
            override fun onIsPlayingChanged(isPlaying: Boolean) {
                if (player !== p) return
                if (isPlaying) hasStarted = true
                checkpoints.update()
                if (!isPlaying && p.playbackState == Player.STATE_READY) save()
            }
        })
        PlaybackChecks.watch(p, pos, timings)
        p.setMediaItem(MediaItem.fromUri(mediaUrl), pos)
        p.prepare()
        p.play()
        if (foreground) playbackLink.start()
    }

    private fun save(periodic: Boolean = false) {
        val p = player ?: return
        if (!hasStarted || p.duration <= 0 || p.playerError != null) return
        if (periodic && (p.currentPosition <= 0 || p.currentPosition >= p.duration)) return
        if (!p.isCurrentMediaItemSeekable && p.currentPosition < resumePoint &&
            p.playbackState != Player.STATE_ENDED) return
        val t = if (p.playbackState == Player.STATE_ENDED) 0.0 else p.currentPosition / 1000.0
        versions[playing]?.first { it.id == playing }?.positionMs = (t * 1000).toLong()
        val body = JSONObject().put("action", "progress").put("id", playing).put("t", t).put("d", p.duration / 1000.0)
        work {
            request("/api/v1/state", body)
            PlaybackChecks.saved((t * 1000).toLong())
        }
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        val p = player
        val key = event.keyCode
        if (key == KeyEvent.KEYCODE_BACK && (p != null || event.eventTime < ignoreBackUntil)) {
            if (event.action == KeyEvent.ACTION_UP && !event.isCanceled && p != null) returnToLibrary()
            return true
        }
        val mediaKey = key == KeyEvent.KEYCODE_MEDIA_REWIND || key == KeyEvent.KEYCODE_MEDIA_FAST_FORWARD
        val arrow = key == KeyEvent.KEYCODE_DPAD_LEFT || key == KeyEvent.KEYCODE_DPAD_RIGHT
        if (p != null && (mediaKey || (arrow && !tracks.hasFocus()))) {
            if (event.action == KeyEvent.ACTION_DOWN && event.repeatCount == 0) {
                if (p.isCurrentMediaItemSeekable) {
                    val forward = key == KeyEvent.KEYCODE_MEDIA_FAST_FORWARD || key == KeyEvent.KEYCODE_DPAD_RIGHT
                    val limit = if (p.duration > 0) p.duration - 1 else Long.MAX_VALUE
                    p.seekTo((p.currentPosition + (if (forward) 10_000L else -10_000L)).coerceIn(0, limit))
                    screen.showController()
                } else {
                    Toast.makeText(this, "当前媒体暂不可跳转", Toast.LENGTH_SHORT).show()
                }
            }
            return true
        }
        return super.dispatchKeyEvent(event)
    }

    private fun closePlayer() {
        playbackLink.stop()
        checkpoints.stop()
        save()
        val previous = player
        player = null
        picking = null
        resumeAfterPick = false
        localSubtitle = false
        selectLocal = false
        videoSource = null
        versionDialog?.dismiss()
        versionDialog = null
        trackDialog?.dismiss()
        trackDialog = null
        tracks.visibility = View.GONE
        screen.player = null
        previous?.release()
        screen.visibility = View.GONE
        scroll.visibility = View.VISIBLE
    }

    private fun returnToLibrary() {
        if (player == null) return
        closePlayer()
        ignoreBackUntil = android.os.SystemClock.uptimeMillis() + 750
        refresh()
    }

    @Deprecated("Activity back handling")
    override fun onBackPressed() {
        if (player != null) returnToLibrary()
        else if (android.os.SystemClock.uptimeMillis() >= ignoreBackUntil) finish()
    }

    override fun onResume() {
        super.onResume()
        foreground = true
        if (resumeAfterPick) {
            resumeAfterPick = false
            player?.play()
        }
        checkpoints.update()
        if (player != null) {
            playbackLink.start()
            return
        }
        if (reloadOnResume) {
            reloadOnResume = false
            refresh()
        } else syncProgress?.invoke()
    }

    override fun onPause() {
        foreground = false
        playbackLink.stop()
        checkpoints.stop()
        progressRequests.cancel()
        super.onPause()
    }

    override fun onStop() {
        if (picking?.awaitingDocument == true) {
            super.onStop()
            return
        }
        if (player != null) {
            closePlayer()
            reloadOnResume = true
        }
        super.onStop()
    }

    override fun onDestroy() {
        epoch++
        disconnectDialog?.dismiss()
        playbackLink.stop()
        if (player != null) closePlayer()
        subtitleReader.shutdownNow()
        linkWorker.shutdownNow()
        handler.removeCallbacksAndMessages(null)
        reasonDialog?.dismiss()
        episodeDialog?.dismiss()
        versionDialog?.dismiss()
        images.shutdownNow()
        worker.shutdown()
        super.onDestroy()
    }
}
