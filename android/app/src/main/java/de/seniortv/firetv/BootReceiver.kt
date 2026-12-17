package de.seniortv.firetv

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Startet Senior-TV nach dem Einschalten und nach einem Update. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(ctx: Context, intent: Intent) {
        ControllerService.start(ctx)
        val i = Intent(ctx, MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
        try {
            ctx.startActivity(i)
        } catch (_: Exception) {
            // neuere Fire OS verbieten Starts aus dem Hintergrund ohne Sonderrecht
        }
    }
}
