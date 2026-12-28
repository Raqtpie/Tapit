import { dragAxis, drawerDrag, MessageHold, type DrawerSide } from './chatInteraction.ts'

type Touch = { pageX: number; pageY: number; touches: { length: number } }
type Driver = {
  select: (side: DrawerSide) => void
  paint: (value: number) => void
  stop: (read?: (value: number) => void) => void
  animate: (to: number, duration: number, done: () => void) => void
}

// Keep touch samples and animation progress out of the React tree. Only mounting
// or removing a panel changes the snapshot consumed by ChatDrawerHost.
export function drawerGesture(driver: Driver, options: () => { width: number; blocked: boolean }) {
  const hold = new MessageHold()
  const listeners = new Set<() => void>()
  let side: DrawerSide | undefined
  let targetOpen = false
  let position: number | undefined = 0 // undefined while native owns the value
  let revision = 0
  let tracking = false
  let x = 0
  let y = 0
  let dx = 0
  let drag: { side: DrawerSide; origin?: number; width: number } | undefined

  const mount = (next?: DrawerSide) => {
    if (side === next) return
    // A closing panel can disappear while a touch is still below the axis
    // threshold. Do not let that touch open the opposite panel.
    tracking = false
    side = next
    if (next) driver.select(next)
    listeners.forEach(notify => notify())
  }
  const settle = (open: boolean) => {
    tracking = false
    if (!side || (!drag && open === targetOpen && position === undefined)) return
    const id = ++revision
    drag = undefined
    targetOpen = open
    const to = Number(open)
    const done = () => {
      if (id !== revision) return
      position = to
      if (!open) mount()
    }
    if (position === to) return done()
    // A short rollback or almost-complete pull should not block the next
    // gesture for the full duration of a button-initiated slide.
    const remaining = position === undefined ? 1 : Math.abs(to - position)
    const duration = Math.max(70, Math.round((open ? 215 : 165) * Math.sqrt(remaining)))
    if (position === undefined) driver.stop()
    position = undefined
    driver.animate(to, duration, done)
  }
  const cancel = () => {
    hold.cancel()
    tracking = false
    if (drag) settle(targetOpen)
  }
  const paint = () => {
    if (!drag || drag.origin === undefined) return
    const next = drawerDrag(drag.side, targetOpen, dx, drag.width, drag.origin).progress
    if (next === position) return
    position = next
    driver.paint(next)
  }
  const begin = (e: Touch) => {
    if (drag || e.touches.length !== 1) return cancel()
    hold.cancel()
    tracking = !options().blocked
    x = e.pageX
    y = e.pageY
    dx = 0
  }
  const capture = (e: Touch) => {
    hold.move(e.pageX, e.pageY, e.touches.length)
    if (!tracking) return false
    if (e.touches.length !== 1 || options().blocked) {
      tracking = false
      return false
    }
    dx = e.pageX - x
    const axis = dragAxis(dx, e.pageY - y)
    if (axis === 'vertical') tracking = false
    return axis === 'horizontal'
  }
  const grant = () => {
    if (!tracking) return
    hold.cancel()
    tracking = false
    const which = side ?? (dx > 0 ? 'left' : 'right')
    drag = { side: which, origin: position, width: options().width }
    mount(which)
    if (position !== undefined) return paint()
    // Re-grabbing a moving drawer must start at its actual native position.
    // A release, cancellation or unmount can beat this asynchronous read.
    const id = ++revision
    driver.stop(value => {
      if (id !== revision || !drag) return
      drag.origin = position = value
      paint()
    })
  }
  const move = (e: Touch) => {
    if (!drag) return
    if (e.touches.length !== 1 || options().blocked) return cancel()
    dx = e.pageX - x
    paint()
  }
  const release = (pageX: number) => {
    if (!drag) return
    if (options().blocked) return cancel()
    dx = pageX - x
    paint()
    settle(drawerDrag(drag.side, targetOpen, dx, drag.width).open)
  }

  return {
    hold, begin, capture, grant, move, release, cancel,
    exclude: () => { tracking = false },
    open: (next: DrawerSide) => {
      if (side) return
      hold.cancel()
      mount(next)
      settle(true)
    },
    dismiss: () => settle(false),
    snapshot: () => side,
    subscribe: (notify: () => void) => {
      listeners.add(notify)
      return () => { listeners.delete(notify) }
    },
    dispose: () => {
      ++revision
      tracking = false
      drag = undefined
      hold.cancel()
      driver.stop()
    },
  }
}
