package de.seniortv.firetv

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.Typeface
import android.os.Handler
import android.os.Looper
import android.util.TypedValue
import android.view.Gravity
import android.view.View
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.qrcode.QRCodeWriter
import org.json.JSONObject

/**
 * Bildschirmeinblendungen wie bei mpv: Sendername (10), Uhr (11),
 * Statusmeldung (12) und Einrichtungsbildschirm mit QR-Codes (13).
 * Größen sind auf 720 Zeilen bezogen, wie im Controller.
 */
class Osd(private val ctx: Context, private val root: FrameLayout) {
    private val layers = HashMap<Int, View>()
    private val main = Handler(Looper.getMainLooper())

    /** px für eine Schriftgröße, die im Controller für 720 Zeilen gedacht ist */
    private fun px(v: Double, scale: Double = 1.0): Float = (v * scale * root.height.coerceAtLeast(720) / 720.0).toFloat()

    fun show(id: Int, o: JSONObject?) {
        layers.remove(id)?.let { root.removeView(it) }
        if (o == null) return
        val scale = o.optDouble("scale", 1.0).takeIf { it > 0 } ?: 1.0
        val v = when (o.optString("kind")) {
            "banner" -> banner(o, scale)
            "clock" -> clock(o, scale)
            "status" -> status(o, scale)
            "setup" -> setup(o, scale)
            else -> return
        }
        layers[id] = v
        root.addView(v)
        // Ebenen in der Reihenfolge ihrer Nummer (Einrichtung oben), Hinweis ganz oben
        for (k in layers.keys.sorted()) layers[k]?.bringToFront()
        toastView?.bringToFront()
    }

    private var toastView: View? = null
    fun toast(text: String) {
        toastView?.let { root.removeView(it) }
        val t = text(text, px(36.0), bold = false).apply {
            setBackgroundColor(0xCC000000.toInt())
            setPadding(px(20.0).toInt(), px(10.0).toInt(), px(20.0).toInt(), px(10.0).toInt())
        }
        root.addView(t, FrameLayout.LayoutParams(FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT,
            Gravity.BOTTOM or Gravity.CENTER_HORIZONTAL).apply { bottomMargin = px(40.0).toInt() })
        toastView = t
        main.postDelayed({ if (toastView === t) { root.removeView(t); toastView = null } }, 8000)
    }

    private fun text(s: String, size: Float, bold: Boolean = true, color: Int = Color.WHITE) = TextView(ctx).apply {
        text = s
        setTextColor(color)
        setTextSize(TypedValue.COMPLEX_UNIT_PX, size)
        if (bold) typeface = Typeface.DEFAULT_BOLD
        setShadowLayer(size / 8, 0f, 0f, Color.BLACK)
    }

    private fun banner(o: JSONObject, sc: Double): View {
        val box = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(px(50.0).toInt(), px(40.0).toInt(), 0, 0)
        }
        box.addView(text(o.optString("title"), px(64.0, sc)))
        o.optString("sub").takeIf { it.isNotEmpty() }?.let { box.addView(text(it, px(40.0, sc), false, 0xFFDDDDDD.toInt())) }
        box.layoutParams = FrameLayout.LayoutParams(-2, -2, Gravity.TOP or Gravity.START)
        return box
    }

    private fun clock(o: JSONObject, sc: Double): View = text(o.optString("title"), px(44.0, sc), false).apply {
        layoutParams = FrameLayout.LayoutParams(-2, -2, Gravity.TOP or Gravity.END).apply {
            topMargin = px(24.0).toInt(); rightMargin = px(40.0).toInt()
        }
    }

    private fun status(o: JSONObject, sc: Double): View {
        val f = FrameLayout(ctx)
        val box = LinearLayout(ctx).apply { orientation = LinearLayout.VERTICAL; gravity = Gravity.CENTER_HORIZONTAL }
        box.addView(text(o.optString("title"), px(72.0, sc)))
        o.optString("sub").takeIf { it.isNotEmpty() }?.let { box.addView(text(it, px(44.0, sc), false, 0xFFDDDDDD.toInt())) }
        f.addView(box, FrameLayout.LayoutParams(-2, -2, Gravity.CENTER))
        o.optString("extra").takeIf { it.isNotEmpty() }?.let {
            f.addView(text(it, px(34.0, sc), false), FrameLayout.LayoutParams(-2, -2, Gravity.BOTTOM or Gravity.CENTER_HORIZONTAL)
                .apply { bottomMargin = px(30.0).toInt() })
        }
        f.layoutParams = FrameLayout.LayoutParams(-1, -1)
        return f
    }

    private fun setup(o: JSONObject, sc: Double): View {
        val f = FrameLayout(ctx).apply { setBackgroundColor(0xF0101820.toInt()) }
        val box = LinearLayout(ctx).apply { orientation = LinearLayout.VERTICAL; gravity = Gravity.CENTER_HORIZONTAL }
        box.addView(text(o.optString("title"), px(56.0, sc)))
        val row = LinearLayout(ctx).apply { orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER }
        val qrs = o.optJSONArray("qrs")
        val qrSize = px(if ((qrs?.length() ?: 0) > 1) 300.0 else 360.0).toInt()
        for (i in 0 until (qrs?.length() ?: 0)) {
            val q = qrs!!.getJSONObject(i)
            val col = LinearLayout(ctx).apply {
                orientation = LinearLayout.VERTICAL; gravity = Gravity.CENTER_HORIZONTAL
                setPadding(px(30.0).toInt(), px(20.0).toInt(), px(30.0).toInt(), 0)
            }
            col.addView(text(q.optString("label"), px(36.0, sc), false))
            col.addView(ImageView(ctx).apply { setImageBitmap(qr(q.optString("data"), qrSize)) },
                LinearLayout.LayoutParams(qrSize, qrSize).apply { topMargin = px(10.0).toInt() })
            row.addView(col)
        }
        box.addView(row)
        val lines = o.optJSONArray("lines")
        for (i in 0 until (lines?.length() ?: 0)) {
            box.addView(text(lines!!.getString(i), px(34.0, sc), false).apply { setPadding(0, px(12.0).toInt(), 0, 0) })
        }
        f.addView(box, FrameLayout.LayoutParams(-2, -2, Gravity.CENTER))
        f.layoutParams = FrameLayout.LayoutParams(-1, -1)
        return f
    }

    private fun qr(data: String, size: Int): Bitmap {
        val m = QRCodeWriter().encode(data, BarcodeFormat.QR_CODE, size, size, mapOf(EncodeHintType.MARGIN to 2))
        val px = IntArray(size * size)
        for (y in 0 until size) for (x in 0 until size) px[y * size + x] = if (m[x, y]) Color.BLACK else Color.WHITE
        return Bitmap.createBitmap(px, size, size, Bitmap.Config.ARGB_8888)
    }
}
