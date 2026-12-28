package dev.tapit.core

import android.content.Context
import expo.modules.interfaces.permissions.Permissions

// The default build has no Firebase dependency and never requests permission.
internal object TapitPush {
  @Suppress("UNUSED_PARAMETER")
  suspend fun status(context: Context, permissions: Permissions?, requestPermission: Boolean) =
    mapOf("platform" to "fcm", "state" to "unavailable")
}
