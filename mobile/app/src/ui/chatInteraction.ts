export type DrawerSide = 'left' | 'right'

// Desktop prompts may end in a line break. Android lays that out as
// another line. Keep the original entry for copying and editing.
export function userBubbleText(text: string) {
  const end = text.trimEnd().length
  const lineBreak = text.slice(end).search(/[\r\n\u2028\u2029]/)
  return lineBreak < 0 ? text : text.slice(0, end + lineBreak)
}

export const drawerWidth = (width: number, side: DrawerSide) =>
  Math.max(1, Math.min(width - 32, side === 'left' ? 304 : 294))

// Lock the axis for the entire touch so a vertical scroll can't become a swipe.
export function dragAxis(dx: number, dy: number) {
  const x = Math.abs(dx)
  const y = Math.abs(dy)
  if (x >= 10 && x > y * 1.2) return 'horizontal'
  return y >= 10 ? 'vertical' : 'waiting'
}

export function drawerDrag(side: DrawerSide, wasOpen: boolean, dx: number, width: number, origin = Number(wasOpen)) {
  const offset = side === 'left' ? dx : -dx
  return {
    progress: Math.max(0, Math.min(1, origin + offset / drawerWidth(width, side))),
    open: wasOpen ? offset >= -54 : offset > 62,
  }
}

export class MessageHold {
  private timer?: ReturnType<typeof setTimeout>
  private x = 0
  private y = 0

  start(x: number, y: number, open: () => void) {
    this.cancel()
    this.x = x
    this.y = y
    this.timer = setTimeout(() => {
      this.timer = undefined
      open()
    }, 470)
  }
  move(x: number, y: number, touches: number) {
    if (touches !== 1 || Math.hypot(x - this.x, y - this.y) > 8) this.cancel()
  }
  cancel = () => {
    if (this.timer !== undefined) clearTimeout(this.timer)
    this.timer = undefined
  }
}

// Android may deliver a nested Text press at the end of a drag, even when
// the transcript is too short to scroll. Remember the whole touch path.
export class LinkTap {
  private start?: { x: number; y: number }
  private cancelled = false

  begin(x: number, y: number, touches: number) {
    this.start = { x, y }
    this.cancelled = touches !== 1
  }
  move(x: number, y: number, touches: number) {
    if (touches !== 1 || (this.start && Math.hypot(x - this.start.x, y - this.start.y) > 8))
      this.cancelled = true
  }
  cancel = () => { this.cancelled = true }
  accept() {
    const allowed = !this.cancelled
    this.start = undefined
    this.cancelled = false
    return allowed
  }
}

// The clipboard can finish after a list cell is recycled, or after another
// copy. Only the latest successful operation may show or clear the checkmark.
export class CopyFeedback {
  private timer?: ReturnType<typeof setTimeout>
  private revision = 0

  cancel = () => {
    this.revision++
    if (this.timer !== undefined) clearTimeout(this.timer)
    this.timer = undefined
  }
  async copy(write: () => Promise<unknown>, show: (copied: boolean) => void) {
    this.cancel()
    const revision = this.revision
    try {
      await write()
    } catch {
      if (revision === this.revision) show(false)
      return
    }
    if (revision !== this.revision) return
    show(true)
    this.timer = setTimeout(() => {
      this.timer = undefined
      if (revision === this.revision) show(false)
    }, 1500)
  }
}
