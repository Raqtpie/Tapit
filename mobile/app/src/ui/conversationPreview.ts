import type { Entry } from '../data/client.ts'

// The newest assistant entry with a reported model can differ from the
// newest one with visible text. Walk only the tail needed by this view.
export function latestAssistant(history: readonly Entry[], field: 'model' | 'text') {
  for (let i = history.length - 1; i >= 0; i--) {
    const entry = history[i]
    if (entry.role === 'assistant' && (field === 'model' ? entry.model : /\S/.test(entry.text))) return entry
  }
}
