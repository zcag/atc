package io.github.zcag.atc

import android.app.assist.AssistStructure
import android.app.assist.AssistStructure.ViewNode
import android.content.ComponentName
import android.content.Context
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.Rect
import android.service.voice.VoiceInteractionSession.AssistState
import android.view.View
import java.io.ByteArrayOutputStream

/** One held side key's picture and text of the screen, which Android hands over separately and in either order. Offers them
 *  to the hold screen through [Shared] once both are in, unless it is atc itself or an app that keeps its screen to itself. */
class Capture(private val c: Context, private val done: () -> Unit) {
    private var shot: Bitmap? = null
    private var shotIn = false
    private var appsIn = false
    private var over = false
    private var component: ComponentName? = null
    private var structure: AssistStructure? = null
    private var url = ""

    fun shot(b: Bitmap?) {
        if (shotIn) return
        shotIn = true
        shot = b
        finish()
    }

    fun app(s: AssistState) {
        if (s.isFocused || structure == null) {
            structure = s.assistStructure
            component = s.assistStructure?.activityComponent
            url = s.assistContent?.takeIf { it.isAppProvidedWebUri }?.webUri?.takeIf { it.scheme == "https" || it.scheme == "http" }?.toString().orEmpty()
        }
        if (s.index >= s.count - 1) appsIn = true
        finish()
    }

    private fun finish() {
        if (!shotIn || !appsIn || over) return
        over = true
        done()
        val pkg = component?.packageName ?: return
        if (pkg == c.packageName) return
        Thread {
            val b = shot
            val dm = c.resources.displayMetrics
            val text = structure?.let { visibleText(it, Rect(0, 0, b?.width ?: dm.widthPixels, b?.height ?: dm.heightPixels)) }.orEmpty()
            val seen = b?.takeUnless { text.isEmpty() && blank(it) }
            if (seen == null && text.isEmpty()) return@Thread
            val label = runCatching { c.packageManager.run { getApplicationLabel(getApplicationInfo(pkg, 0)).toString() } }.getOrDefault("")
            Shared.screen(label, url, text, seen?.let { ByteArrayOutputStream().also { o -> it.compress(Bitmap.CompressFormat.JPEG, 85, o) }.toByteArray() })
        }.start()
    }

    private companion object {
        const val MAX_TEXT = 12000

        /** An app that blocks screenshots comes out black between the system's own bars. */
        fun blank(b: Bitmap): Boolean {
            val small = Bitmap.createScaledBitmap(b, 24, 48, true)
            return (6 until 42).all { y -> (0 until 24).all { x -> small.getPixel(x, y).let { Color.red(it) + Color.green(it) + Color.blue(it) < 6 } } }
        }

        fun visibleText(s: AssistStructure, screen: Rect): String {
            val lines = mutableListOf<String>()
            fun walk(n: ViewNode, x: Int, y: Int) {
                if (n.visibility != View.VISIBLE || n.isAssistBlocked) return
                val left = x + n.left
                val top = y + n.top
                val here = n.width > 0 && n.height > 0 && Rect.intersects(screen, Rect(left, top, left + n.width, top + n.height))
                val said = (n.text?.takeIf { it.isNotBlank() } ?: n.contentDescription)?.toString()?.trim().orEmpty()
                if (here && said.isNotEmpty() && said != lines.lastOrNull()) lines += said
                for (i in 0 until n.childCount) walk(n.getChildAt(i), left - n.scrollX, top - n.scrollY)
            }
            for (i in 0 until s.windowNodeCount) s.getWindowNodeAt(i).run { walk(rootViewNode, left, top) }
            return lines.joinToString("\n").take(MAX_TEXT)
        }
    }
}
