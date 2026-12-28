package dev.tapit.core

import android.app.Activity
import android.app.Application
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner
import java.lang.ref.WeakReference

// Only the main looper owns the lease. Workers enqueue handle transitions
// while holding their own handles lock. An old module never clears a new one.
internal object ConnectionLease : Application.ActivityLifecycleCallbacks {
  private const val WINDOW_MS = 5 * 60 * 1000L
  private val main = Handler(Looper.getMainLooper())
  private val connected = mutableSetOf<Any>()
  private var watching = false
  private var visible = WeakReference<Activity>(null)
  private var until = 0L
  private var running: TapitConnectionService? = null
  private val expire = Runnable { finish() }

  fun handlesChanged(owner: Any, online: Boolean, current: () -> Activity?) {
    main.post {
      if (online) {
        connected.add(owner)
        val activity = current() ?: return@post
        watch(activity)
        if ((activity as? LifecycleOwner)?.lifecycle?.currentState == Lifecycle.State.RESUMED) {
          visible = WeakReference(activity)
        }
      } else {
        connected.remove(owner)
        if (connected.isEmpty()) finish()
      }
    }
  }

  private fun watch(activity: Activity) {
    if (watching) return
    activity.application.registerActivityLifecycleCallbacks(this)
    watching = true
  }

  fun resumed(activity: Activity) {
    main.post {
      if (connected.isNotEmpty() && !watching) {
        watch(activity)
        if ((activity as? LifecycleOwner)?.lifecycle?.currentState == Lifecycle.State.RESUMED)
          visible = WeakReference(activity)
      }
    }
  }

  override fun onActivityResumed(activity: Activity) {
    visible = WeakReference(activity)
    finish()
  }

  // API 29+ calls this before onPause, while the activity is still active.
  // A late network open, a background retry or a timer can never start a FGS.
  override fun onActivityPrePaused(activity: Activity) = leaving(activity)
  override fun onActivityPaused(activity: Activity) {
    if (Build.VERSION.SDK_INT < 29) leaving(activity)
  }

  private fun leaving(activity: Activity) {
    if (visible.get() !== activity) return
    visible.clear()
    if (connected.isEmpty() || activity.isFinishing || activity.isChangingConfigurations) return
    until = SystemClock.elapsedRealtime() + WINDOW_MS
    main.removeCallbacks(expire)
    main.postDelayed(expire, WINDOW_MS)
    val intent = Intent(activity, TapitConnectionService::class.java)
    try {
      if (Build.VERSION.SDK_INT >= 26) activity.startForegroundService(intent)
      else activity.startService(intent)
    } catch (_: RuntimeException) {
      // Android may already have withdrawn the foreground start exemption.
      finish()
    }
  }

  fun promoted(service: TapitConnectionService, startId: Int) {
    if (connected.isEmpty() || SystemClock.elapsedRealtime() >= until) {
      service.stopSelfResult(startId)
      return
    }
    running = service
  }

  private fun finish() {
    main.removeCallbacks(expire)
    until = 0L
    // A pending start must first call startForeground, even if the user
    // returned immediately. promoted() then stops the expired start ID.
    running?.stopSelf()
    running = null
  }

  fun stopped(service: TapitConnectionService) {
    if (running === service) running = null
  }

  override fun onActivityCreated(activity: Activity, state: Bundle?) {}
  override fun onActivityStarted(activity: Activity) {}
  override fun onActivityStopped(activity: Activity) {}
  override fun onActivitySaveInstanceState(activity: Activity, state: Bundle) {}
  override fun onActivityDestroyed(activity: Activity) {
    if (visible.get() === activity) visible.clear()
  }
}
