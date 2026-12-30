package io.github.zcag.atc

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.media.MediaRecorder
import android.os.Build
import android.util.Log
import java.io.File
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.concurrent.Executors
import kotlin.concurrent.thread

/** Voice messages left for the assistant without a call. A finished one is a file until atc says it has it, so it
 *  outlives the page, the app and a reboot; a job sends what could not go at once. */
object Left {
    enum class Is { On, Dropped, Sent, Kept, Failed }

    private const val JOB = 71
    private const val NOTE = 71
    private const val CHANNEL = "left"
    private const val TAIL_MS = 250L
    private const val LONGEST_MS = 10 * 60_000

    private val mic = Executors.newSingleThreadExecutor()
    private val sending = Any()
    @Volatile private var on: Recording? = null

    private class Recording(val rec: MediaRecorder, val part: File, val focus: AudioFocusRequest, val tell: (Is, String) -> Unit)

    val recording get() = on != null

    private fun dir(c: Context) = File(c.filesDir, "left").apply { mkdirs() }
    private fun waiting(c: Context) = dir(c).listFiles { f -> f.extension == "ogg" }.orEmpty().sortedBy { it.name }

    /** Records until [stop]. [tell] hears that it is on, and then how sending went. */
    fun start(c: Context, tell: (Is, String) -> Unit) = mic.execute {
        if (on != null) return@execute
        dir(c).listFiles { f -> f.extension == "part" }?.forEach { it.delete() }
        val part = File(dir(c), "%d-%s.part".format(Locale.ROOT, System.currentTimeMillis(), randomHex().take(8)))
        val speech = AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_ASSISTANT).setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build()
        val focus = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT_EXCLUSIVE).setAudioAttributes(speech).build()
        val rec = if (Build.VERSION.SDK_INT >= 31) MediaRecorder(c) else @Suppress("DEPRECATION") MediaRecorder()
        runCatching {
            rec.setAudioSource(MediaRecorder.AudioSource.VOICE_RECOGNITION)
            rec.setOutputFormat(MediaRecorder.OutputFormat.OGG)
            rec.setAudioEncoder(MediaRecorder.AudioEncoder.OPUS)
            rec.setAudioChannels(1)
            rec.setAudioSamplingRate(16_000)
            rec.setAudioEncodingBitRate(32_000)
            rec.setMaxDuration(LONGEST_MS)
            rec.setOutputFile(part)
            rec.setOnInfoListener { _, what, _ -> if (what == MediaRecorder.MEDIA_RECORDER_INFO_MAX_DURATION_REACHED) stop(c, true) }
            rec.prepare()
            audio(c).requestAudioFocus(focus)
            rec.start()
        }.onSuccess {
            on = Recording(rec, part, focus, tell)
            tell(Is.On, "")
        }.onFailure {
            Log.w("atc", "left: could not record", it)
            rec.release()
            audio(c).abandonAudioFocusRequest(focus)
            part.delete()
            tell(Is.Failed, "The microphone did not open. Another app may be using it.")
        }
    }

    /** How loud it is now, 0 to 100. */
    fun level() = runCatching { on?.rec?.maxAmplitude }.getOrNull()?.let { (100 * Math.sqrt(it / 32767.0)).toInt() } ?: 0

    /** Ends the recording: [send] keeps and sends it, otherwise it is thrown away. */
    fun stop(c: Context, send: Boolean) = mic.execute {
        val r = on ?: return@execute
        if (send) Thread.sleep(TAIL_MS)
        on = null
        val ok = runCatching { r.rec.stop() }.isSuccess
        r.rec.release()
        audio(c).abandonAudioFocusRequest(r.focus)
        if (!send) {
            r.part.delete()
            return@execute r.tell(Is.Dropped, "")
        }
        val done = File(dir(c), r.part.nameWithoutExtension + ".ogg")
        if (!ok || r.part.length() == 0L || !r.part.renameTo(done)) {
            r.part.delete()
            return@execute r.tell(Is.Failed, "Nothing was recorded. Try again.")
        }
        schedule(c)
        thread {
            val why = flush(c)
            if (done.exists()) r.tell(Is.Kept, why ?: "atc did not take it.") else r.tell(Is.Sent, "")
        }
    }

    fun retry(c: Context, tell: (Is, String) -> Unit) = thread {
        val why = flush(c)
        if (why == null) tell(Is.Sent, "") else tell(Is.Kept, why)
    }

    fun pending(c: Context) = waiting(c).isNotEmpty()

    /** Sends every waiting message, oldest first, and returns why it stopped, null when none is left. atc takes one
     *  sent twice only once, so an answer lost on the way does no harm. */
    fun flush(c: Context): String? = synchronized(sending) {
        for (f in waiting(c)) {
            val server = Prefs(c).server?.trimEnd('/') ?: return "Set up atc's server first."
            val r = runCatching { Net.send(c, "$server/api/left/${f.nameWithoutExtension}", f.readBytes(), "audio/ogg") }
            if (r.getOrNull()?.first !in 200..299) return Answer.why(server, r).also { note(c, it) }
            f.delete()
        }
        c.getSystemService(NotificationManager::class.java).cancel(NOTE)
        null
    }

    private fun schedule(c: Context) {
        c.getSystemService(JobScheduler::class.java).schedule(
            JobInfo.Builder(JOB, ComponentName(c, LeftJob::class.java))
                .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                .setBackoffCriteria(15_000, JobInfo.BACKOFF_POLICY_LINEAR)
                .setPersisted(true)
                .build())
    }

    private fun note(c: Context, why: String) {
        val all = waiting(c)
        val first = all.firstOrNull() ?: return
        val at = SimpleDateFormat("HH:mm", Locale.ROOT).format(Date(first.name.substringBefore('-').toLong()))
        val body = "$why It is kept on this phone and goes out by itself."
        val nm = c.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Voice messages not sent yet", NotificationManager.IMPORTANCE_LOW))
        nm.notify(NOTE, Notification.Builder(c, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(if (all.size == 1) "Voice message from $at not sent yet" else "${all.size} voice messages not sent yet")
            .setContentText(body)
            .setStyle(Notification.BigTextStyle().bigText(body))
            .setContentIntent(Push.opener(c, "/"))
            .setOnlyAlertOnce(true)
            .build())
    }

    private fun audio(c: Context) = c.getSystemService(AudioManager::class.java)
}

class LeftJob : JobService() {
    override fun onStartJob(params: JobParameters): Boolean {
        thread { jobFinished(params, Left.flush(this) != null) }
        return true
    }

    override fun onStopJob(params: JobParameters) = true
}
