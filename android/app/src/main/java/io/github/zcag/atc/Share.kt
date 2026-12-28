package io.github.zcag.atc

import android.app.Activity
import android.content.ClipData
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.provider.OpenableColumns
import android.webkit.WebResourceResponse
import android.widget.Toast
import androidx.core.content.FileProvider
import kotlinx.coroutines.flow.MutableStateFlow
import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayInputStream
import java.io.File
import java.io.FileInputStream
import java.io.InputStream

class ShareActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val intent = intent
        Thread {
            val failed = runCatching { Shared.take(this, intent) }.exceptionOrNull()
            runOnUiThread {
                if (failed == null) startActivity(
                    Intent(this, MainActivity::class.java)
                        .putExtra(MainActivity.EXTRA_PATH, "/#/share?n=${System.currentTimeMillis()}" + (Targets.sessionOf(intent.getStringExtra(Intent.EXTRA_SHORTCUT_ID))?.let { "&to=$it" } ?: ""))
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
                )
                else Toast.makeText(this, "atc could not read what was shared: ${failed.message}", Toast.LENGTH_LONG).show()
                finish()
            }
        }.start()
    }
}

object Shared {
    private const val MAX = 64L shl 20
    private const val PREFIX = "/__shared/"
    @Volatile private var payload: JSONObject? = null
    @Volatile private var files: List<Item> = emptyList()
    @Volatile private var base: String? = null
    /** Counts the screens captured, so an open page learns of one that arrives after it. */
    val screens = MutableStateFlow(0)

    private class Item(val type: String, val open: () -> InputStream)

    private fun dir(c: Context) = File(c.cacheDir, "shared")

    fun take(c: Context, intent: Intent) {
        val d = dir(c)
        d.deleteRecursively()
        d.mkdirs()
        @Suppress("DEPRECATION")
        val uris = when (intent.action) {
            Intent.ACTION_SEND_MULTIPLE -> intent.getParcelableArrayListExtra<Uri>(Intent.EXTRA_STREAM).orEmpty()
            else -> listOfNotNull(intent.getParcelableExtra<Uri>(Intent.EXTRA_STREAM))
        }
        val root = "$PREFIX${randomHex()}/"
        val kept = mutableListOf<Item>()
        val list = JSONArray()
        var skipped = 0
        uris.forEachIndexed { i, uri ->
            val (name, size) = describe(c, uri, i)
            if (size > MAX) return@forEachIndexed run { skipped++ }
            val type = c.contentResolver.getType(uri) ?: intent.type ?: "application/octet-stream"
            val f = File(d, "$i")
            val copied = c.contentResolver.openInputStream(uri)?.use { input -> f.outputStream().use { input.copyTo(it) } } ?: return@forEachIndexed
            if (copied > MAX) return@forEachIndexed run { f.delete(); skipped++ }
            list.put(JSONObject().put("name", name).put("type", type).put("size", copied).put("url", "$root${kept.size}"))
            kept += Item(type) { FileInputStream(f) }
        }
        var text = intent.getCharSequenceExtra(Intent.EXTRA_TEXT)?.toString().orEmpty()
        if (skipped > 0) text = "$text\n($skipped file(s) over 64 MB were left out)".trim()
        files = kept
        base = root
        payload = JSONObject()
            .put("text", text)
            .put("subject", intent.getStringExtra(Intent.EXTRA_SUBJECT).orEmpty())
            .put("files", list)
    }

    /** What was on the screen under a held side key. It stays in memory: nothing of it is written or sent until the user does.
     *  [own] says it was atc itself, so there is no other app to go back to. */
    fun screen(app: String, url: String, text: String, own: Boolean, jpeg: ByteArray?) {
        val root = "$PREFIX${randomHex()}/"
        files = listOfNotNull(jpeg?.let { Item("image/jpeg") { ByteArrayInputStream(it) } })
        base = root
        payload = JSONObject()
            .put("screen", JSONObject().put("app", app).put("url", url).put("text", text).put("own", own))
            .put("files", JSONArray().apply {
                if (jpeg != null) put(JSONObject().put("name", "screen.jpg").put("type", "image/jpeg").put("size", jpeg.size).put("url", "${root}0"))
            })
        screens.value++
    }

    /** Android's own share sheet for the captured screen: the picture alone, or what it said when there is none. Null when it is gone. */
    fun sheet(c: Context): Intent? {
        val screen = payload?.optJSONObject("screen") ?: return null
        val send = Intent(Intent.ACTION_SEND)
        val shot = files.firstOrNull()
        if (shot == null) send.setType("text/plain").putExtra(Intent.EXTRA_TEXT, listOf(screen.optString("url"), screen.optString("text")).filter { it.isNotEmpty() }.joinToString("\n\n"))
        else {
            val f = File(File(c.cacheDir, "open").apply { deleteRecursively(); mkdirs() }, "screen.jpg")
            f.outputStream().use { out -> shot.open().use { it.copyTo(out) } }
            val uri = FileProvider.getUriForFile(c, "${c.packageName}.files", f)
            send.setType(shot.type).putExtra(Intent.EXTRA_STREAM, uri).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION).clipData = ClipData.newRawUri(null, uri)
        }
        return Intent.createChooser(send, null)
            .putExtra(Intent.EXTRA_EXCLUDE_COMPONENTS, arrayOf(ComponentName(c, ShareActivity::class.java)))
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    }

    val ownScreen get() = payload?.optJSONObject("screen")?.optBoolean("own") == true

    fun dropScreen() {
        if (payload?.has("screen") != true) return
        payload = null
        files = emptyList()
        base = null
    }

    private fun describe(c: Context, uri: Uri, i: Int): Pair<String, Long> {
        var name = uri.lastPathSegment?.substringAfterLast('/') ?: "shared-$i"
        var size = -1L
        runCatching {
            c.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use {
                if (it.moveToFirst()) {
                    it.getString(0)?.let { n -> name = n }
                    if (!it.isNull(1)) size = it.getLong(1)
                }
            }
        }
        return name to size
    }

    fun json() = payload?.toString() ?: "null"

    fun clear(c: Context) {
        payload = null
        files = emptyList()
        base = null
        dir(c).deleteRecursively()
    }

    fun serve(path: String?): WebResourceResponse? {
        if (path?.startsWith(PREFIX) != true) return null
        val item = sharedIndex(path, base)?.let(files::getOrNull) ?: return WebResourceResponse("text/plain", null, 404, "Not Found", null, null)
        return WebResourceResponse(item.type, null, item.open())
    }
}
