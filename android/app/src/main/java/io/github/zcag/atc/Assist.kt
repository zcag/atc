package io.github.zcag.atc

import android.app.KeyguardManager
import android.content.Intent
import android.graphics.Bitmap
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.service.voice.VoiceInteractionService
import android.service.voice.VoiceInteractionSession
import android.service.voice.VoiceInteractionSessionService
import android.speech.RecognitionService
import android.speech.SpeechRecognizer

class AssistService : VoiceInteractionService() {
    override fun onReady() {
        super.onReady()
        active = this
        Car.watch(this)
    }

    override fun onShutdown() {
        active = null
        Car.unwatch()
        super.onShutdown()
    }

    override fun onLaunchVoiceAssistFromKeyguard() = startActivity(Live.assist(this))

    companion object {
        @Volatile private var active: AssistService? = null

        fun open(path: String) = active?.runCatching {
            showSession(Bundle().apply { putString(MainActivity.EXTRA_PATH, path) }, 0)
        }?.isSuccess == true
    }
}

/** Opens the hold screen, or the page it was asked for. The screen underneath comes a moment later, and only while the
 *  session is still shown: hiding it cancels what Android has yet to hand over, so it stays, with no window, until then. */
class AssistSessionService : VoiceInteractionSessionService() {
    override fun onNewSession(args: Bundle?) = object : VoiceInteractionSession(this) {
        private val ui = Handler(Looper.getMainLooper())
        private val giveUp = Runnable { hide() }
        private var capture: Capture? = null

        override fun onPrepareShow(args: Bundle?, showFlags: Int) {
            setUiEnabled(false)
            super.onPrepareShow(args, showFlags)
        }

        override fun onShow(args: Bundle?, showFlags: Int) {
            super.onShow(args, showFlags)
            ui.removeCallbacks(giveUp)
            Shared.dropScreen()
            val page = args?.getString(MainActivity.EXTRA_PATH)
            val coming = page == null && showFlags and SHOW_WITH_ASSIST != 0 && userDisabledShowContext and SHOW_WITH_ASSIST == 0 &&
                !context.getSystemService(KeyguardManager::class.java).isKeyguardLocked
            capture = if (coming) Capture(context) { ui.removeCallbacks(giveUp); hide() } else null
            startAssistantActivity(Intent(context, MainActivity::class.java).apply {
                if (page != null) putExtra(MainActivity.EXTRA_PATH, page) else putExtra(MainActivity.EXTRA_ASSIST, true)
            })
            if (coming) ui.postDelayed(giveUp, 3000) else hide()
        }

        override fun onHide() {
            super.onHide()
            capture = null
        }

        override fun onHandleAssist(state: AssistState) { capture?.app(state) }
        override fun onHandleScreenshot(screenshot: Bitmap?) { capture?.shot(screenshot) }
    }
}

class AssistRecognition : RecognitionService() {
    override fun onStartListening(intent: Intent?, listener: Callback) = listener.error(SpeechRecognizer.ERROR_CLIENT)
    override fun onCancel(listener: Callback?) {}
    override fun onStopListening(listener: Callback?) {}
}
