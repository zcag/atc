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
    }

    override fun onShutdown() {
        active = null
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
 *  session is still shown: hiding it cancels what Android has yet to hand over, so it stays, with no window, until then.
 *  It opens in atc's own task, not with startAssistantActivity: that one makes a second atc whose card in recents is blank.
 *  Over atc itself the hold screen would replace the page being captured, so there it opens once the capture is in. */
class AssistSessionService : VoiceInteractionSessionService() {
    override fun onNewSession(args: Bundle?) = object : VoiceInteractionSession(this) {
        private val ui = Handler(Looper.getMainLooper())
        private val giveUp = Runnable { captured() }
        private var capture: Capture? = null
        private var waiting: Intent? = null

        private fun captured() {
            ui.removeCallbacks(giveUp)
            waiting?.let(context::startActivity)
            waiting = null
            hide()
        }

        override fun onPrepareShow(args: Bundle?, showFlags: Int) {
            setUiEnabled(false)
            super.onPrepareShow(args, showFlags)
        }

        override fun onShow(args: Bundle?, showFlags: Int) {
            super.onShow(args, showFlags)
            ui.removeCallbacks(giveUp)
            Shared.dropScreen()
            waiting = null
            val page = args?.getString(MainActivity.EXTRA_PATH)
            val over = MainActivity.shown
            val coming = page == null && over?.onHold() != true && showFlags and SHOW_WITH_ASSIST != 0 && userDisabledShowContext and SHOW_WITH_ASSIST == 0 &&
                !context.getSystemService(KeyguardManager::class.java).isKeyguardLocked
            capture = if (coming) Capture(context, ::captured) else null
            val open = Intent(context, MainActivity::class.java).apply {
                if (page != null) putExtra(MainActivity.EXTRA_PATH, page) else putExtra(MainActivity.EXTRA_ASSIST, true).putExtra(MainActivity.EXTRA_OVER_ATC, over != null)
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
            }
            if (coming && over != null) waiting = open else context.startActivity(open)
            if (coming) ui.postDelayed(giveUp, if (over != null) 1000 else 3000) else hide()
        }

        override fun onHide() {
            super.onHide()
            capture = null
            waiting = null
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
