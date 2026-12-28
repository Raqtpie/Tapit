package dev.tapit.core

/** Offline JVM checks. See this module's README for the two-file invocation. */
fun main() {
  val first = "0123456789abcdef".repeat(2)
  val second = "1".repeat(32)
  val wake = mapOf("event" to "approval", "route" to first)
  check(PushWake.parse(wake)?.approval == true)
  check(PushWake.parse(wake + ("event" to "done"))?.approval == false)
  check(PushWake.parse(wake)?.route == first)
  check(PushWake.parse(wake + ("title" to "unexpected")) == null)
  check(PushWake.parse(wake + ("event" to "other")) == null)
  check(PushWake.parse(wake - "event") == null)
  check(PushWake.parse(wake - "route") == null)
  for (route in listOf("", first.drop(1), first + "f", first.uppercase(), first + "\n", "g".repeat(32))) {
    check(PushWake.parse(wake + ("route" to route)) == null)
    PushInbox.tapped(route)
  }
  PushInbox.tapped(null)
  check(PushInbox.take() == null)

  // Tap before the bridge exists, then a warm tap. Reading consumes one item.
  PushInbox.tapped(first)
  val events = mutableListOf<String>()
  val old: (String) -> Unit = { error("old bridge notified") }
  val current: (String) -> Unit = { events.add(it) }
  PushInbox.listen(old)
  PushInbox.listen(current)
  PushInbox.detach(old)
  PushInbox.tapped(second)
  PushInbox.tokenChanged()
  check(events == listOf("onPushRoute", "onPushToken"))
  check(PushInbox.take() == first)
  check(PushInbox.take() == second)
  check(PushInbox.take() == null)
  PushInbox.detach(current)
  PushInbox.tokenChanged()
  val burst = (0..39).map { it.toString(16).padStart(32, '0') }
  burst.forEach(PushInbox::tapped)
  check(events.size == 2)
  check(generateSequence { PushInbox.take() }.toList() == burst.takeLast(32))
}
