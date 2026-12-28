// Only a trailing, host-advertised Persistent tier gets the separate ∞ stop.
export function effortTrack(agent: string, efforts: string[], width: number) {
  const hasInfinity = agent === 'codex' && efforts.length >= 3 && efforts.at(-1) === 'persistent'
  const max = efforts.length - 1
  const last = hasInfinity ? max - 1 : max
  const gap = hasInfinity ? 48 : 0
  const travel = Math.max(1, width - 38 - gap)
  const ultra = 19 + travel
  return { hasInfinity, max, last, gap, travel, ultra }
}

export const holdDuration = 960
export function effortPoint(track: ReturnType<typeof effortTrack>, x: number, locked: boolean) {
  const { hasInfinity, max, last, travel, ultra } = track
  if (hasInfinity && locked && x >= ultra - 6) return { index: max, tier: max, charge: false }
  const charge = hasInfinity && x > ultra + 5
  const index = charge ? last + 0.36 : Math.min(1, Math.max(0, (x - 19) / travel)) * last
  return { index, tier: Math.round(index), charge }
}
