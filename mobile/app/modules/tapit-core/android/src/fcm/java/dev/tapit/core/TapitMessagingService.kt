package dev.tapit.core

import android.Manifest
import android.app.Activity
import android.app.Notification
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import java.util.UUID

private const val ROUTE_EXTRA = "dev.tapit.core.route"

class TapitMessagingService : FirebaseMessagingService() {
  override fun onNewToken(token: String) {
    Handler(Looper.getMainLooper()).post { PushInbox.tokenChanged() }
  }

  override fun onMessageReceived(message: RemoteMessage) {
    if (message.notification != null) return
    val wake = PushWake.parse(message.data) ?: return
    if (Build.VERSION.SDK_INT >= 33 &&
        checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
    try {
      val manager = getSystemService(NotificationManager::class.java) ?: return
      if (!TapitPush.enabled(manager)) return
      TapitPush.channel(this, manager)

      // Intent matching ignores extras. Give each tap an unrelated identity
      // so simultaneous notifications cannot replace one another's route.
      val tag = UUID.randomUUID().toString()
      val tap = Intent(this, PushRouteActivity::class.java)
        .setAction("dev.tapit.core.TAP.$tag")
        .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        .putExtra(ROUTE_EXTRA, wake.route)
      val pending = PendingIntent.getActivity(
        this, 0, tap, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_ONE_SHOT,
      )
      val builder = if (Build.VERSION.SDK_INT >= 26) {
        Notification.Builder(this, TapitPush.CHANNEL)
      } else {
        @Suppress("DEPRECATION")
        Notification.Builder(this).setPriority(Notification.PRIORITY_HIGH)
      }
      val text = if (wake.approval) R.string.tapit_event_approval else R.string.tapit_event_done
      manager.notify(tag, 1, builder
        .setSmallIcon(R.drawable.tapit_event)
        .setContentTitle("Tapit")
        .setContentText(getString(text))
        .setAutoCancel(true)
        .setVisibility(Notification.VISIBILITY_PRIVATE)
        .setContentIntent(pending)
        .build())
    } catch (_: RuntimeException) {
      // The OS may withdraw notification permission between check and post.
    }
  }
}

/** Only an explicit, immutable app-created PendingIntent can enter this activity. */
class PushRouteActivity : Activity() {
  override fun onCreate(savedInstanceState: Bundle?) {
    super.onCreate(savedInstanceState)
    try {
      val launch = packageManager.getLaunchIntentForPackage(packageName) ?: return
      if (savedInstanceState == null) PushInbox.tapped(intent.getStringExtra(ROUTE_EXTRA))
      // Keep the route out of the exported launcher, URLs and task history.
      startActivity(launch.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP))
    } finally {
      finish()
    }
  }
}
