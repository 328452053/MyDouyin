package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.hasAnyChild
import androidx.compose.ui.test.hasParent
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.ChannelKind
import dev.margbug.mydouyin.tv.core.ChannelTab
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.CoreEndpoint
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.Shelf
import java.util.concurrent.CopyOnWriteArrayList
import okhttp3.HttpUrl
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowLooper

private fun ytCard(id: String, title: String, author: String = "TechLab", authorId: String = "UC1") =
    MediaCard(Mode.YOUTUBE, id, title, subtitle = "1万次观看 · 2天前", author = author, authorId = authorId, aspect = Aspect.LANDSCAPE, durationSec = 600)

/** The Android ends of Core's #758 YouTube features, phone and TV, against a stub Core. */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class YouTube758WiringTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val server = MockWebServer()
    private data class Sent(val call: String, val url: HttpUrl, val body: String)
    private val requests = CopyOnWriteArrayList<Sent>()
    private lateinit var vm: AppViewModel

    /** Answers by "METHOD /path"; what is not here answers {}. */
    private val routes = mutableMapOf<String, (HttpUrl, String) -> String>()

    @Before fun setUp() {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val url = request.requestUrl!!
                val body = request.body.readUtf8()
                val call = "${request.method} ${url.encodedPath}"
                requests += Sent(call, url, body)
                return MockResponse().setBody(routes[call]?.invoke(url, body) ?: "{}")
            }
        }
        server.start()
        val app = compose.activity.application
        if (app.applicationInfo.nativeLibraryDir == null) app.applicationInfo.nativeLibraryDir = app.cacheDir.absolutePath
        vm = AppViewModel(app)
        await { vm.core != CoreUi.Starting }
        AppViewModel::class.java.getDeclaredField("client").apply {
            isAccessible = true
            set(vm, CoreClient(CoreEndpoint(apiBaseUrl = server.url("/").toString())))
        }
        AppViewModel::class.java.getDeclaredMethod("setCore", CoreUi::class.java).apply {
            isAccessible = true
            invoke(vm, CoreUi.Ready)
        }
    }

    @After fun tearDown() {
        compose.runOnIdle { vm.playback.close() }
        repeat(20) {
            ShadowLooper.idleMainLooper()
            Thread.sleep(10)
        }
        server.shutdown()
    }

    private fun await(ready: () -> Boolean) {
        compose.waitUntil(5_000) {
            ShadowLooper.idleMainLooper()
            ready()
        }
        compose.waitForIdle()
    }

    private fun sent(call: String) = requests.filter { it.call == call }
    /** A tap on a phone; on TV, where a card takes OK and not touch, the click action of the cover above the title. */
    private fun clickCard(title: String, tv: Boolean) {
        if (tv) compose.onAllNodes(hasClickAction() and hasParent(hasAnyChild(hasText(title))))[0].performSemanticsAction(SemanticsActions.OnClick)
        else compose.onNodeWithText(title).performClick()
    }

    private fun page(p: FeedPage) = CoreJson.encodeToString(FeedPage.serializer(), p)

    /** YouTube on [channel], its feed answered by [feed] from the request's cursor and filter. */
    private fun openYouTube(channel: ChannelTab, tv: Boolean, feed: (cursor: String, filter: String) -> FeedPage) {
        routes["GET /api/v1/modes/youtube/channels"] = { _, _ ->
            """{"channels":[${CoreJson.encodeToString(ChannelTab.serializer(), channel)}]}"""
        }
        routes["GET /api/v1/modes/youtube/feed"] = { url, _ ->
            page(feed(url.queryParameter("cursor").orEmpty(), url.queryParameter("filter").orEmpty()))
        }
        compose.runOnIdle { vm.selectMode(Mode.YOUTUBE) }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides tv) { AppRoot(vm) } }
        await { vm.feeds[vm.feedKey(Mode.YOUTUBE, channel.id)]?.load is Load.Ready }
    }

    // --- 媒体库: the account's own playlists, each a shelf its cursor pages (8651d116)

    private val library = ChannelTab("library", "媒体库", ChannelKind.MINE)
    private val firstPage = ytCard("pl-a", "歌单里的第一个视频")
    private val secondPage = ytCard("pl-b", "歌单翻页后的视频")

    private fun libraryFeed(cursor: String, @Suppress("UNUSED_PARAMETER") filter: String): FeedPage = when (cursor) {
        "" -> FeedPage(
            shelves = listOf(
                Shelf("FEhistory", "观看记录", Aspect.LANDSCAPE, listOf(ytCard("h1", "看过的视频"))),
                Shelf("VLPL1", "通勤歌单", Aspect.LANDSCAPE, listOf(firstPage), hasMore = true, cursor = "VLPL1|c2"),
            ),
        )
        "VLPL1|c2" -> FeedPage(items = listOf(secondPage))
        else -> error("unexpected cursor $cursor")
    }

    private fun playlistShelf() = vm.feeds[vm.feedKey(Mode.YOUTUBE, "library")]?.load?.valueOrNull?.shelves?.single { it.id == "VLPL1" }

    private fun assertPlaylistPagedAndPlays(tv: Boolean) {
        openYouTube(library, tv, ::libraryFeed)
        compose.onNodeWithText("通勤歌单").assertIsDisplayed()
        // A shelf whose end is in view asks for its next page by its own cursor, once.
        await { playlistShelf()?.items?.map { it.id } == listOf("pl-a", "pl-b") }
        assertEquals(listOf("VLPL1|c2"), sent("GET /api/v1/modes/youtube/feed").mapNotNull { it.url.queryParameter("cursor")?.ifEmpty { null } })
        assertEquals(false, playlistShelf()?.hasMore)
        assertEquals("library", sent("GET /api/v1/modes/youtube/feed").last().url.queryParameter("channel"))

        routes["POST /api/v1/play"] = { _, _ -> """{"sessionId":"p","source":"youtube","id":"pl-a","streamUrl":"${server.url("/v.mp4")}"}""" }
        clickCard(firstPage.title, tv)
        await { sent("POST /api/v1/play").isNotEmpty() }
        assertEquals("pl-a", CoreJson.decodeFromString(PlayRequest.serializer(), sent("POST /api/v1/play").first().body).id)
        assertEquals("the playlist is the queue", listOf("pl-a", "pl-b"), vm.playbackQueue?.cards?.map { it.id })
    }

    @Test fun phoneLibraryPagesAPlaylistShelfAndPlaysFromIt() = assertPlaylistPagedAndPlays(tv = false)

    @Test fun tvLibraryPagesAPlaylistShelfAndPlaysFromIt() = assertPlaylistPagedAndPlays(tv = true)
}
