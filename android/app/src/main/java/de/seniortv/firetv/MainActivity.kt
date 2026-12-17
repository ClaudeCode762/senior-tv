package de.seniortv.firetv

import android.app.Activity
import android.graphics.Color
import android.os.Build
import android.os.Bundle
import android.view.Gravity
import android.view.KeyEvent
import android.view.SurfaceView
import android.view.View
import android.view.WindowManager
import android.provider.Settings
import android.widget.FrameLayout
import android.widget.Toast
import androidx.media3.common.VideoSize

/** Vollbild-Fernsehen: Video, Einblendungen, Fernbedienung → Controller. */
class MainActivity : Activity() {
    private lateinit var root: FrameLayout
    private lateinit var surface: SurfaceView
    private lateinit var osd: Osd
    private var bridge: PlayerBridge? = null
    private var aspect = 16f / 9f

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        root = FrameLayout(this).apply { setBackgroundColor(Color.BLACK) }
        surface = SurfaceView(this)
        root.addView(surface, FrameLayout.LayoutParams(-1, -1, Gravity.CENTER))
        setContentView(root)
        osd = Osd(this, root)
        root.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> layoutVideo() }
        ControllerService.start(this)
        hintHomeGuard()
    }

    /** Einmaliger Hinweis, solange der Home-Tasten-Dienst nicht eingeschaltet ist. */
    private fun hintHomeGuard() {
        val enabled = Settings.Secure.getString(contentResolver, Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES)
            ?.contains("$packageName/") == true
        val prefs = getSharedPreferences("ui", MODE_PRIVATE)
        if (enabled || prefs.getBoolean("homeHint", false)) return
        prefs.edit().putBoolean("homeHint", true).apply()
        Toast.makeText(
            this,
            "Damit die Home-Taste zu Senior-TV zurückführt: Einstellungen → Bedienungshilfen → „Senior-TV Home-Taste“ einschalten.",
            Toast.LENGTH_LONG,
        ).show()
    }

    override fun onStart() {
        super.onStart()
        hideSystemUi()
        if (bridge == null) bridge = PlayerBridge(this, surface, osd)
    }

    override fun onStop() {
        // im Hintergrund nicht weiterstreamen; beim Zurückkehren spielt der Controller weiter
        bridge?.release()
        bridge = null
        super.onStop()
    }

    @Suppress("DEPRECATION")
    private fun hideSystemUi() {
        if (Build.VERSION.SDK_INT >= 19) {
            window.decorView.systemUiVisibility = (View.SYSTEM_UI_FLAG_FULLSCREEN or View.SYSTEM_UI_FLAG_HIDE_NAVIGATION
                or View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY or View.SYSTEM_UI_FLAG_LAYOUT_STABLE)
        }
    }

    fun setVideoAspect(size: VideoSize) {
        if (size.width > 0 && size.height > 0) {
            aspect = size.width * size.pixelWidthHeightRatio / size.height
            layoutVideo()
        }
    }

    private fun layoutVideo() {
        val w = root.width
        val h = root.height
        if (w == 0 || h == 0) return
        val (vw, vh) = if (w.toFloat() / h > aspect) (h * aspect).toInt() to h else w to (w / aspect).toInt()
        val lp = surface.layoutParams as FrameLayout.LayoutParams
        if (lp.width != vw || lp.height != vh) {
            lp.width = vw; lp.height = vh; lp.gravity = Gravity.CENTER
            surface.layoutParams = lp
        }
    }

    /** Tasten, die das System behalten soll (Lautstärke regelt Fire TV über den Fernseher). */
    private val systemKeys = setOf(
        KeyEvent.KEYCODE_VOLUME_UP, KeyEvent.KEYCODE_VOLUME_DOWN, KeyEvent.KEYCODE_VOLUME_MUTE,
        KeyEvent.KEYCODE_HOME, KeyEvent.KEYCODE_POWER, KeyEvent.KEYCODE_SEARCH, KeyEvent.KEYCODE_MENU,
    )

    override fun dispatchKeyEvent(e: KeyEvent): Boolean {
        if (e.keyCode in systemKeys) return super.dispatchKeyEvent(e)
        val action = when {
            e.action == KeyEvent.ACTION_UP -> "up"
            e.repeatCount > 0 -> "repeat"
            else -> "down"
        }
        bridge?.sendKey(e.keyCode, action)
        return true // auch "Zurück": die App bleibt offen
    }
}
