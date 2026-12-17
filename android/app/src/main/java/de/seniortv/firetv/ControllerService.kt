package de.seniortv.firetv

import android.app.Service
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.os.IBinder
import android.util.Log
import java.io.File
import java.io.FileOutputStream

/**
 * Startet den Senior-TV-Controller (Go-Programm, als libseniortv.so mitgeliefert)
 * und startet ihn neu, falls er endet. Er liefert Webinterface, Senderliste,
 * SAT>IP und steuert den Player dieser App über 127.0.0.1:PLAYER_PORT.
 */
class ControllerService : Service() {
    companion object {
        const val PLAYER_PORT = 8556
        const val WEB_PORT = 8080
        private const val TAG = "SeniorTV"
        @Volatile private var worker: Thread? = null
        @Volatile private var process: Process? = null

        fun start(ctx: Context) {
            ctx.startService(Intent(ctx, ControllerService::class.java))
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        synchronized(Companion) {
            if (worker?.isAlive != true) {
                worker = Thread({ loop() }, "controller").apply { isDaemon = true; start() }
            }
        }
        return START_STICKY
    }

    override fun onDestroy() {
        process?.destroy()
        super.onDestroy()
    }

    private fun loop() {
        while (true) {
            try {
                runOnce()
            } catch (e: Exception) {
                Log.e(TAG, "Controller", e)
            }
            Thread.sleep(3000)
        }
    }

    private fun runOnce() {
        val bin = File(applicationInfo.nativeLibraryDir, "libseniortv.so")
        val data = File(filesDir, "data").apply { mkdirs() }
        val channels = File(filesDir, "channels.json")
        assets.open("channels.json").use { i -> channels.outputStream().use { i.copyTo(it) } }
        val log = File(filesDir, "controller.log")
        if (log.length() > 2_000_000) log.renameTo(File(filesDir, "controller.log.1"))

        val cmd = listOf(
            bin.path,
            "-data", data.path,
            "-channels", channels.path,
            "-listen", ":$WEB_PORT",
            "-app-player", "127.0.0.1:$PLAYER_PORT",
            "-satip-proxy", "127.0.0.1:8554",
            "-socket", File(cacheDir, "mpv.sock").path,
            "-mpv-config", "/dev/null",
            "-dns", dnsServers().joinToString(","),
        )
        Log.i(TAG, "starte ${cmd.joinToString(" ")}")
        val pb = ProcessBuilder(cmd).redirectErrorStream(true)
        pb.environment()["TMPDIR"] = cacheDir.path
        pb.environment()["HOME"] = filesDir.path
        val p = pb.start()
        process = p
        // Ausgabe ins Protokoll (Redirect.appendTo gibt es erst ab Android 8)
        FileOutputStream(log, true).use { out ->
            p.inputStream.use { it.copyTo(out) }
        }
        val rc = p.waitFor()
        Log.w(TAG, "Controller beendet ($rc)")
    }

    private fun dnsServers(): List<String> {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
        val out = mutableListOf<String>()
        try {
            @Suppress("DEPRECATION")
            for (n in cm.allNetworks) {
                cm.getLinkProperties(n)?.dnsServers?.forEach { a -> a.hostAddress?.let { out += it } }
            }
        } catch (e: Exception) {
            Log.w(TAG, "DNS", e)
        }
        return out.filter { !it.contains(':') }.distinct() // IPv4 genügt
    }
}
