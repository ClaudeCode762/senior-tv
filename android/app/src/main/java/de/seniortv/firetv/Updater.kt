package de.seniortv.firetv

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.util.Log
import java.io.File
import java.net.HttpURLConnection
import java.net.URL

/** Lädt die neue APK aus dem GitHub-Release und öffnet den Installer (Bestätigen mit OK). */
object Updater {
    fun install(ctx: Context, url: String, status: (String) -> Unit) {
        Thread {
            try {
                status("Update wird geladen …")
                val apk = if (Build.VERSION.SDK_INT >= 24) File(ctx.cacheDir, "update.apk")
                else File(ctx.filesDir, "update.apk")
                download(url, apk)
                val uri: Uri = if (Build.VERSION.SDK_INT >= 24) {
                    Uri.parse("content://de.seniortv.firetv.apk/update.apk")
                } else {
                    apk.setReadable(true, false)
                    ctx.filesDir.setExecutable(true, false)
                    Uri.fromFile(apk)
                }
                val i = Intent(Intent.ACTION_VIEW)
                    .setDataAndType(uri, "application/vnd.android.package-archive")
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_GRANT_READ_URI_PERMISSION)
                status("Update geladen – bitte mit OK bestätigen")
                ctx.startActivity(i)
            } catch (e: Exception) {
                Log.e("SeniorTV", "Update", e)
                status("Update fehlgeschlagen: ${e.message}")
            }
        }.start()
    }

    private fun download(url: String, to: File) {
        var u = URL(url)
        repeat(6) {
            val c = u.openConnection() as HttpURLConnection
            c.instanceFollowRedirects = false
            c.connectTimeout = 15000
            c.readTimeout = 60000
            c.setRequestProperty("User-Agent", "seniortv-firetv")
            when (c.responseCode) {
                in 300..399 -> { u = URL(u, c.getHeaderField("Location")); c.disconnect(); return@repeat }
                200 -> {
                    val tmp = File(to.path + ".part")
                    c.inputStream.use { i -> tmp.outputStream().use { i.copyTo(it) } }
                    tmp.renameTo(to)
                    return
                }
                else -> throw RuntimeException("HTTP ${c.responseCode}")
            }
        }
        throw RuntimeException("zu viele Weiterleitungen")
    }
}
