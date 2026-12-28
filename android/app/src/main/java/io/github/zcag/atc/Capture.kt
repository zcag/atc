package io.github.zcag.atc

import android.content.ComponentName
import android.content.Context
import android.graphics.Bitmap
import android.graphics.Color
import android.service.voice.VoiceInteractionSession.AssistState
import java.io.ByteArrayOutputStream

/** One held side key's picture of the screen and the app it was in, which Android hands over separately and in
 *  either order. Offers them to the hold screen through [Shared] once both are in, unless the app keeps its screen to itself. */
class Capture(private val c: Context, private val done: () -> Unit) {
    private var shot: Bitmap? = null
    private var shotIn = false
    private var appsIn = false
    private var over = false
    private var component: ComponentName? = null
    private var url = ""

    fun shot(b: Bitmap?) {
        if (shotIn) return
        shotIn = true
        shot = b
        finish()
    }

    fun app(s: AssistState) {
        if (s.isFocused || component == null) {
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
        Thread {
            val seen = shot?.takeUnless(::blank) ?: return@Thread
            val label = runCatching { c.packageManager.run { getApplicationLabel(getApplicationInfo(pkg, 0)).toString() } }.getOrDefault("")
            Shared.screen(label, url, pkg == c.packageName, ByteArrayOutputStream().also { seen.compress(Bitmap.CompressFormat.JPEG, 85, it) }.toByteArray())
        }.start()
    }

    private companion object {
        /** An app that blocks screenshots comes out black between the system's own bars. */
        fun blank(b: Bitmap): Boolean {
            val small = Bitmap.createScaledBitmap(b, 24, 48, true)
            return (6 until 42).all { y -> (0 until 24).all { x -> small.getPixel(x, y).let { Color.red(it) + Color.green(it) + Color.blue(it) < 6 } } }
        }
    }
}
