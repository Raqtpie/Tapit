package dev.tapit.core

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context
import android.os.Build
import com.google.android.gms.common.ConnectionResult
import com.google.android.gms.common.GoogleApiAvailabilityLight
import com.google.firebase.messaging.FirebaseMessaging
import expo.modules.interfaces.permissions.Permissions
import expo.modules.interfaces.permissions.PermissionsResponseListener
import expo.modules.interfaces.permissions.PermissionsStatus
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.resume

internal object TapitPush {
  const val CHANNEL = "tapit_events"

  private fun result(state: String, token: String? = null) = buildMap {
    put("platform", "fcm")
    put("state", state)
    if (token != null) put("token", token)
  }

  private suspend fun permission(permissions: Permissions, request: Boolean): PermissionsStatus =
    suspendCancellableCoroutine { continuation ->
      val name = Manifest.permission.POST_NOTIFICATIONS
      val listener = PermissionsResponseListener {
        continuation.resume(it[name]?.status ?: PermissionsStatus.DENIED)
      }
      if (request && !permissions.hasGrantedPermissions(name)) permissions.askForPermissions(listener, name)
      else permissions.getPermissions(listener, name)
    }

  private suspend fun token(messaging: FirebaseMessaging): String? = withTimeoutOrNull(15_000L) {
    suspendCancellableCoroutine { continuation ->
      messaging.token.addOnCompleteListener { task ->
        continuation.resume(if (task.isSuccessful) task.result?.takeIf { it.isNotBlank() } else null)
      }
    }
  }

  fun enabled(manager: NotificationManager): Boolean =
    manager.areNotificationsEnabled() && (Build.VERSION.SDK_INT < 26 ||
      manager.getNotificationChannel(CHANNEL)?.importance != NotificationManager.IMPORTANCE_NONE)

  fun channel(context: Context, manager: NotificationManager) {
    if (Build.VERSION.SDK_INT < 26) return
    manager.createNotificationChannel(NotificationChannel(
      CHANNEL, context.getString(R.string.tapit_events_channel), NotificationManager.IMPORTANCE_HIGH,
    ))
  }

  suspend fun status(context: Context, permissions: Permissions?, requestPermission: Boolean): Map<String, String> {
    try {
      val services = GoogleApiAvailabilityLight.getInstance()
      if (services.isGooglePlayServicesAvailable(context) != ConnectionResult.SUCCESS) return result("unavailable")
      val manager = context.getSystemService(NotificationManager::class.java) ?: return result("unavailable")
      val messaging = FirebaseMessaging.getInstance()
      // Auto-init defaults to false in the manifest. Enable refresh only after
      // a successful, explicit opt-in. A passive status read never opts in.
      val optedIn = messaging.isAutoInitEnabled
      val permission = if (Build.VERSION.SDK_INT >= 33) {
        permission(permissions ?: return result("unavailable"), requestPermission)
      } else PermissionsStatus.GRANTED
      if (permission == PermissionsStatus.UNDETERMINED && !optedIn) return result("prompt")
      if (permission != PermissionsStatus.GRANTED || !enabled(manager)) {
        // The daemon can unregister the current token even after a settings
        // revocation on a previous launch. No app-managed token copy on disk.
        return result("denied", if (optedIn) token(messaging) else null)
      }
      if (!requestPermission && !optedIn) return result("granted")
      channel(context, manager)
      val current = token(messaging) ?: return result("unavailable")
      if (!enabled(manager)) return result("denied", current)
      if (!optedIn) messaging.isAutoInitEnabled = true
      return result("granted", current)
    } catch (cancelled: CancellationException) {
      throw cancelled
    } catch (_: RuntimeException) {
      // Never forward SDK diagnostics, payloads or tokens through exceptions.
      return result("unavailable")
    }
  }
}
