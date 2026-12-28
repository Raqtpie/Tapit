// Hermes and Node both iterate strings by Unicode code point.
export function utf8Length(text: string) {
  let n = 0
  for (const ch of text) {
    const value = ch.codePointAt(0) ?? 0
    n += value < 128 ? 1 : value < 2048 ? 2 : value < 65536 ? 3 : 4
  }
  return n
}
