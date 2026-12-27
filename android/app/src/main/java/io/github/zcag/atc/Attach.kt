package io.github.zcag.atc

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.MediaStore
import android.provider.OpenableColumns
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import androidx.core.content.FileProvider
import java.io.File
import java.io.IOException

/**
 * What a file field in the page opens. A system chooser can't offer these: it shows only the highest-ranked app for
 * picking a file, which hides the gallery, and it can't ask for the camera permission.
 */
class Attach(private val a: Activity) {
    private var answer: ValueCallback<Array<Uri>>? = null
    private var photo: File? = null

    fun choose(callback: ValueCallback<Array<Uri>>, params: WebChromeClient.FileChooserParams): Boolean {
        give(null)
        answer = callback
        val types = params.acceptTypes.filter { it.isNotEmpty() }
        val files = params.createIntent()
        fun takes(kind: String) = types.isEmpty() || types.any { it.startsWith(kind) }
        if (!takes("image") && !takes("video")) return open(files, FILE).let { true }
        val kind = if (!takes("video")) "image/*" else if (!takes("image")) "video/*" else null
        Ui(a).menu("Attach", listOfNotNull(
            Ui.Act("Gallery") { open(gallery(kind, params.mode == WebChromeClient.FileChooserParams.MODE_OPEN_MULTIPLE), FILE) },
            if (takes("image")) Ui.Act("Camera") { camera() } else null,
            Ui.Act("Files") { open(files, FILE) },
        )) { give(null) }
        return true
    }

    private fun gallery(kind: String?, many: Boolean) =
        if (Build.VERSION.SDK_INT >= 33) Intent(MediaStore.ACTION_PICK_IMAGES).apply {
            if (kind != null) type = kind
            if (many) putExtra(MediaStore.EXTRA_PICK_IMAGES_MAX, MediaStore.getPickImagesMaxLimit())
        } else Intent(Intent.ACTION_PICK, MediaStore.Images.Media.EXTERNAL_CONTENT_URI).putExtra(Intent.EXTRA_ALLOW_MULTIPLE, many)

    /** An app that lists the camera permission, as the QR scanner makes this one do, may open the camera app only once it holds it. */
    private fun camera() {
        if (a.checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED)
            return a.requestPermissions(arrayOf(Manifest.permission.CAMERA), CAMERA)
        val f = File(a.cacheDir, "photo-${System.currentTimeMillis()}.jpg")
        photo = f
        open(Intent(MediaStore.ACTION_IMAGE_CAPTURE)
            .putExtra(MediaStore.EXTRA_OUTPUT, uri(f))
            .addFlags(Intent.FLAG_GRANT_WRITE_URI_PERMISSION or Intent.FLAG_GRANT_READ_URI_PERMISSION), SHOT)
    }

    private fun uri(f: File) = FileProvider.getUriForFile(a, "${a.packageName}.files", f)

    private fun open(i: Intent, request: Int) {
        runCatching { a.startActivityForResult(i, request) }.onFailure { failed("Nothing on this phone opens that.") }
    }

    private fun failed(why: String) {
        give(null)
        Ui(a).message("Can't attach", why)
    }

    private fun give(uris: Array<Uri>?) {
        answer?.onReceiveValue(uris)
        answer = null
        photo = null
    }

    fun permission(request: Int, grants: IntArray): Boolean {
        if (request != CAMERA) return false
        if (grants.firstOrNull() == PackageManager.PERMISSION_GRANTED) camera()
        else failed("atc may not use the camera. Allow it in the phone's settings, under Apps, atc, Permissions.")
        return true
    }

    fun result(request: Int, code: Int, data: Intent?): Boolean {
        if (request != FILE && request != SHOT) return false
        val picked = data?.clipData?.let { c -> List(c.itemCount) { c.getItemAt(it).uri } } ?: listOfNotNull(data?.data)
        when {
            code != Activity.RESULT_OK -> give(null)
            request == SHOT -> give(photo?.takeIf { it.length() > 0 }?.let { arrayOf(uri(it)) })
            else -> keep(picked)
        }
        return true
    }

    /** The page gets copies: it refuses to upload a file whose date changes after the pick, and a gallery may write its file only when it is first read. */
    private fun keep(picked: List<Uri>) {
        val mine = answer
        Thread {
            val dir = File(a.cacheDir, "attach")
            dir.listFiles()?.filter { it.lastModified() < System.currentTimeMillis() - DAY }?.forEach { it.deleteRecursively() }
            val copies = runCatching { picked.mapIndexed { i, u -> uri(copy(u, File(dir, "${System.currentTimeMillis()}-$i"))) } }
            a.runOnUiThread {
                if (answer !== mine) return@runOnUiThread
                copies.fold({ give(it.toTypedArray()) }) { failed("The file couldn't be read: ${it.message ?: it.javaClass.simpleName}") }
            }
        }.start()
    }

    private fun copy(from: Uri, dir: File): File {
        val name = a.contentResolver.query(from, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)
            ?.use { if (it.moveToFirst()) it.getString(0) else null }?.substringAfterLast('/')?.takeIf { it.trim('.').isNotBlank() } ?: "file"
        dir.mkdirs()
        val to = File(dir, name)
        (a.contentResolver.openInputStream(from) ?: throw IOException("nothing to read")).use { i -> to.outputStream().use { i.copyTo(it) } }
        return to
    }

    private companion object {
        const val FILE = 2
        const val SHOT = 3
        const val CAMERA = 4
        const val DAY = 24 * 3600_000L
    }
}
