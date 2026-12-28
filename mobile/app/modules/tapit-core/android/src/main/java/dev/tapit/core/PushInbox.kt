package dev.tapit.core

import java.lang.ref.WeakReference

private val routePattern = Regex("[0-9a-f]{32}")

/** Only opaque handles from the two supported wake events enter the app. */
internal class PushWake private constructor(val approval: Boolean, val route: String) {
  companion object {
    fun parse(data: Map<String, String>): PushWake? {
      if (data.size != 2) return null
      val route = data["route"]?.takeIf(routePattern::matches) ?: return null
      return when (data["event"]) {
        "approval" -> PushWake(true, route)
        "done" -> PushWake(false, route)
        else -> null
      }
    }
  }
}

// A tap can start a new process before the Expo module or JS listeners exist.
// Keep taps in memory across bridge recreation. Events only signal a fresh read.
internal object PushInbox {
  const val ROUTE = "onPushRoute"
  const val TOKEN = "onPushToken"
  private const val LIMIT = 32
  private val taps = ArrayDeque<String>()
  private var observer = WeakReference<((String) -> Unit)>(null)

  @Synchronized fun listen(signal: (String) -> Unit) {
    observer = WeakReference(signal)
  }

  @Synchronized fun detach(signal: (String) -> Unit) {
    if (observer.get() === signal) observer.clear()
  }

  fun tapped(route: String?) {
    if (route == null || !routePattern.matches(route)) return
    val signal = synchronized(this) {
      if (taps.size == LIMIT) taps.removeFirst()
      taps.addLast(route)
      observer.get()
    }
    signal?.invoke(ROUTE)
  }

  fun tokenChanged() {
    synchronized(this) { observer.get() }?.invoke(TOKEN)
  }

  @Synchronized fun take(): String? = taps.removeFirstOrNull()
}
