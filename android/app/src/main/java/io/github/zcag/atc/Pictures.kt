package io.github.zcag.atc

import android.content.Context
import android.os.Handler
import android.os.Looper
import android.util.Base64
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import java.util.concurrent.ConcurrentLinkedQueue

/** The video of a live character, as it arrives from atc (/api/call/face), until the page drawing it takes it. */
class Pictures(private val c: Context, private val url: String) {
    private val got = ConcurrentLinkedQueue<ByteString>()
    private val ui = Handler(Looper.getMainLooper())
    @Volatile private var closed = false
    private var ws: WebSocket? = null

    init {
        open()
    }

    private fun open() {
        if (closed) return
        ws = Net.webSocket(c, url, object : WebSocketListener() {
            override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                got.offer(bytes)
                while (got.size > KEEP) got.poll()
            }

            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) = again()
            override fun onClosed(webSocket: WebSocket, code: Int, reason: String) = again()
        })
    }

    private fun again() {
        ui.postDelayed({ open() }, RETRY_MS)
    }

    /** Everything since the last time, each in base64 with a space between: a bridge call only carries text. */
    fun take(): String {
        if (got.isEmpty()) return ""
        val s = StringBuilder()
        while (true) {
            val b = got.poll() ?: break
            if (s.isNotEmpty()) s.append(' ')
            s.append(Base64.encodeToString(b.toByteArray(), Base64.NO_WRAP))
        }
        return s.toString()
    }

    fun close() {
        closed = true
        ws?.cancel()
    }

    private companion object {
        const val KEEP = 300
        const val RETRY_MS = 1500L
    }
}
