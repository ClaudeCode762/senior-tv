package de.seniortv.firetv

import android.accessibilityservice.AccessibilityService
import android.content.Intent
import android.os.SystemClock
import android.view.accessibility.AccessibilityEvent

/**
 * Fire OS lässt Apps die Home-Taste nicht abfangen. Dieser Bedienungshilfe-Dienst
 * merkt, wenn die Amazon-Startseite erscheint, und holt Senior-TV sofort zurück –
 * nach Home-Taste und nach dem Einschalten (Autostart auch unter Fire OS 8).
 * Einstellungen bleiben erreichbar: Home lange drücken → Schnellmenü → Einstellungen.
 */
class HomeGuardService : AccessibilityService() {
    private var last = 0L

    override fun onAccessibilityEvent(event: AccessibilityEvent?) {
        if (event?.eventType != AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED) return
        val pkg = event.packageName?.toString() ?: return
        if (pkg !in launchers()) return
        val now = SystemClock.elapsedRealtime()
        if (now - last < 1500) return
        last = now
        startActivity(
            Intent(this, MainActivity::class.java).addFlags(
                Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT
            )
        )
    }

    override fun onInterrupt() {}

    private var cached: Set<String>? = null

    /** Amazon-Startseiten plus alle anderen installierten Startoberflächen außer uns. */
    private fun launchers(): Set<String> {
        cached?.let { return it }
        val home = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_HOME)
        val found = packageManager.queryIntentActivities(home, 0)
            .map { it.activityInfo.packageName }
            .filter { it != packageName && it != "android" && !it.contains("settings") }
        return (KNOWN + found).also { cached = it }
    }

    companion object {
        val KNOWN = setOf(
            "com.amazon.tv.launcher",
            "com.amazon.firehomestarter",
            "com.amazon.tv.leanbacklauncher",
        )
    }
}
