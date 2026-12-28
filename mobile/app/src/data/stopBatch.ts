import type { Room } from './client.ts'

type Host = {
  current: () => boolean
  eligible: (room: Room) => boolean
  preview: (room: Room) => Promise<string | undefined>
  stop: (room: Room, turn: string) => Promise<'submitted' | 'skipped' | 'unknown'>
}

export type BatchSummary = { submitted: number; skipped: number; unknown: number }
export type StopBatch = {
  count: number
  unavailable: number
  current: () => boolean
  confirm: () => Promise<BatchSummary>
}

// Created only by the explicit running-list action. Capture the original room
// identity and host-confirmed turn before the user sees the confirmation count.
export async function prepareStops(rows: Room[], host: Host): Promise<StopBatch> {
  const candidates = [...new Map(rows.map(room => [room.key, room])).values()]
  const targets: { room: Room; turn: string }[] = []
  for (const room of candidates) {
    if (!host.current()) break
    if (!host.eligible(room)) continue
    const turn = await host.preview(room)
    if (turn && turn !== 'idle' && host.current() && host.eligible(room))
      targets.push({room, turn})
  }
  const unavailable = candidates.length - targets.length
  let claimed = false
  return {
    count: targets.length, unavailable, current: host.current,
    async confirm() {
      const outcome = {submitted:0, skipped:unavailable, unknown:0}
      if (claimed) return {...outcome, skipped:candidates.length}
      claimed = true
      for (const {room,turn} of targets) {
        if (!host.current() || !host.eligible(room)) { outcome.skipped++; continue }
        room.paused = true
        const result = await host.stop(room, turn)
        outcome[result]++
      }
      return outcome
    },
  }
}
