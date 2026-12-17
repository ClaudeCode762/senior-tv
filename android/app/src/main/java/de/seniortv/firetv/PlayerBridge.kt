package de.seniortv.firetv

import android.os.Handler
import android.os.Looper
import android.util.Log
import android.view.SurfaceView
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.TrackSelectionOverride
import androidx.media3.common.Tracks
import androidx.media3.common.VideoSize
import androidx.media3.exoplayer.ExoPlayer
import org.json.JSONArray
import org.json.JSONObject
import java.io.BufferedReader
import java.io.InputStreamReader
import java.io.OutputStream
import java.net.Socket
import java.util.concurrent.Executors

/**
 * Verbindet den Player (ExoPlayer) mit dem Controller. Der Controller spricht
 * dieselben JSON-Befehle wie mit mpv (loadfile, stop, get/set_property,
 * osd-overlay …); hier wird die benötigte Teilmenge umgesetzt.
 */
class PlayerBridge(
    private val activity: MainActivity,
    surface: SurfaceView,
    private val osd: Osd,
) {
    private val main = Handler(Looper.getMainLooper())
    private val io = Executors.newSingleThreadExecutor()
    private val player: ExoPlayer = ExoPlayer.Builder(activity).build()
    @Volatile private var out: OutputStream? = null
    @Volatile private var running = true
    private var muted = false
    private var volume = 1f
    private var sentLoaded = false
    private var sentRestart = false
    private var audioTracks = listOf<Pair<Tracks.Group, Int>>()

    init {
        player.setVideoSurfaceView(surface)
        player.addListener(object : Player.Listener {
            override fun onTracksChanged(tracks: Tracks) {
                if (!sentLoaded && !tracks.isEmpty) {
                    sentLoaded = true
                    event("file-loaded")
                }
            }

            override fun onIsPlayingChanged(isPlaying: Boolean) {
                if (isPlaying && !sentRestart) {
                    sentRestart = true
                    event("playback-restart")
                }
            }

            override fun onPlaybackStateChanged(state: Int) {
                if (state == Player.STATE_ENDED) event("end-file", "reason" to "eof")
            }

            override fun onPlayerError(error: PlaybackException) {
                if (error.errorCode == PlaybackException.ERROR_CODE_BEHIND_LIVE_WINDOW) {
                    player.seekToDefaultPosition()
                    player.prepare()
                    return
                }
                Log.w(TAG, "Wiedergabe", error)
                event("end-file", "reason" to "error", "file_error" to (error.errorCodeName + ": " + (error.message ?: "")))
            }

            override fun onVideoSizeChanged(size: VideoSize) {
                activity.setVideoAspect(size)
            }
        })
        Thread({ connectLoop() }, "player-bridge").apply { isDaemon = true; start() }
    }

    fun release() {
        running = false
        try { out?.close() } catch (_: Exception) {}
        player.release()
    }

    fun sendKey(code: Int, action: String) {
        send(JSONObject().put("event", "key").put("code", "a$code").put("action", action))
    }

    // ---- Verbindung ----

    private fun connectLoop() {
        while (running) {
            try {
                Socket("127.0.0.1", ControllerService.PLAYER_PORT).use { s ->
                    s.tcpNoDelay = true
                    out = s.getOutputStream()
                    Log.i(TAG, "mit Controller verbunden")
                    val r = BufferedReader(InputStreamReader(s.getInputStream(), Charsets.UTF_8))
                    while (running) {
                        val line = r.readLine() ?: break
                        val msg = try { JSONObject(line) } catch (_: Exception) { continue }
                        main.post { handle(msg) }
                    }
                }
            } catch (_: Exception) {
                // Controller startet noch
            }
            out = null
            if (running) Thread.sleep(1000)
        }
    }

    private fun send(o: JSONObject) {
        val s = out ?: return
        val line = (o.toString() + "\n").toByteArray(Charsets.UTF_8)
        io.execute {
            try { s.write(line); s.flush() } catch (_: Exception) {}
        }
    }

    private fun event(name: String, vararg kv: Pair<String, Any>) {
        val o = JSONObject().put("event", name)
        kv.forEach { (k, v) -> o.put(k, v) }
        send(o)
    }

    private fun reply(id: Any?, data: Any? = null, error: String = "success") {
        if (id == null) return
        val o = JSONObject().put("request_id", id).put("error", error)
        if (data != null) o.put("data", data)
        send(o)
    }

    // ---- Befehle ----

    private fun handle(msg: JSONObject) {
        val id = msg.opt("request_id")
        val raw = msg.opt("command")
        try {
            when (raw) {
                is JSONArray -> handleArray(id, raw)
                is JSONObject -> handleNamed(id, raw)
                else -> reply(id, error = "invalid parameter")
            }
        } catch (e: Exception) {
            Log.w(TAG, "Befehl $raw", e)
            reply(id, error = "error running command")
        }
    }

    private fun handleArray(id: Any?, c: JSONArray) {
        when (c.optString(0)) {
            "loadfile" -> { load(c.getString(1)); reply(id) }
            "stop", "quit" -> { player.stop(); player.clearMediaItems(); reply(id) }
            "cycle" -> {
                if (c.optString(1) == "mute") setMute(!muted)
                reply(id)
            }
            "get_property" -> getProperty(id, c.getString(1))
            "set_property" -> { setProperty(c.getString(1), c.opt(2)); reply(id) }
            else -> reply(id)
        }
    }

    private fun handleNamed(id: Any?, c: JSONObject) {
        when (c.optString("name")) {
            "osd-overlay" -> {
                val layer = c.optInt("id")
                val data = if (c.optString("format") == "none") null else c.optJSONObject("osd")
                osd.show(layer, data)
                reply(id)
            }
            "seniortv-install-update" -> {
                Updater.install(activity, c.getString("url")) { s -> main.post { osd.toast(s) } }
                reply(id)
            }
            "loadfile" -> { load(c.getString("url")); reply(id) }
            else -> reply(id)
        }
    }

    private fun load(url: String) {
        sentLoaded = false
        sentRestart = false
        val b = MediaItem.Builder().setUri(url)
        when {
            url.contains(".m3u8") -> b.setMimeType(MimeTypes.APPLICATION_M3U8)
            url.contains("/satip") -> b.setMimeType(MimeTypes.VIDEO_MP2T)
        }
        player.setMediaItem(b.build())
        player.prepare()
        player.playWhenReady = true
    }

    private fun setMute(m: Boolean) {
        muted = m
        player.volume = if (m) 0f else volume
    }

    private fun getProperty(id: Any?, name: String) {
        when (name) {
            "time-pos" -> if (player.playbackState == Player.STATE_IDLE) reply(id, error = "property unavailable")
                else reply(id, player.currentPosition / 1000.0)
            "mute" -> reply(id, muted)
            "volume" -> reply(id, (volume * 100).toDouble())
            "current-vo" -> reply(id, "android")
            "idle-active" -> reply(id, player.playbackState == Player.STATE_IDLE)
            "track-list" -> reply(id, trackList())
            else -> reply(id, error = "property unavailable")
        }
    }

    private fun trackList(): JSONArray {
        val arr = JSONArray()
        val audio = mutableListOf<Pair<Tracks.Group, Int>>()
        for (g in player.currentTracks.groups) {
            for (i in 0 until g.length) {
                val f = g.getTrackFormat(i)
                val type = when (g.type) {
                    C.TRACK_TYPE_AUDIO -> "audio"
                    C.TRACK_TYPE_VIDEO -> "video"
                    C.TRACK_TYPE_TEXT -> "sub"
                    else -> continue
                }
                val o = JSONObject().put("type", type).put("selected", g.isTrackSelected(i))
                if (type == "audio") {
                    audio += g to i
                    o.put("id", audio.size)
                }
                f.label?.let { o.put("title", it) }
                f.language?.let { o.put("lang", it) }
                arr.put(o)
            }
        }
        audioTracks = audio
        return arr
    }

    private fun setProperty(name: String, v: Any?) {
        when (name) {
            "volume" -> {
                volume = ((v as? Number)?.toFloat() ?: 100f).div(100f).coerceIn(0f, 1f)
                if (!muted) player.volume = volume
            }
            "mute" -> setMute(v == true || v == "yes")
            "aid" -> {
                val n = (v as? Number)?.toInt() ?: return
                if (audioTracks.isEmpty()) trackList()
                val (g, i) = audioTracks.getOrNull(n - 1) ?: return
                player.trackSelectionParameters = player.trackSelectionParameters.buildUpon()
                    .setOverrideForType(TrackSelectionOverride(g.mediaTrackGroup, i))
                    .build()
            }
            "alang" -> {
                val lang = (v as? String)?.split(",")?.firstOrNull() ?: return
                player.trackSelectionParameters = player.trackSelectionParameters.buildUpon()
                    .setPreferredAudioLanguage(lang).build()
            }
            "hls-bitrate" -> {
                val max = (v as? String)?.toIntOrNull() ?: (v as? Number)?.toInt() ?: Int.MAX_VALUE
                player.trackSelectionParameters = player.trackSelectionParameters.buildUpon()
                    .setMaxVideoBitrate(max).build()
            }
            "sub-visibility" -> {
                val on = v == true || v == "yes"
                player.trackSelectionParameters = player.trackSelectionParameters.buildUpon()
                    .setTrackTypeDisabled(C.TRACK_TYPE_TEXT, !on).build()
            }
            // sid, sub-scale, … : ohne Wirkung in der App
        }
    }

    companion object { private const val TAG = "SeniorTV" }
}
