import { memo, useLayoutEffect, useRef, useState } from 'react'
import { AccessibilityInfo, AppState } from 'react-native'
import { AssistantMarkdown } from './AssistantMarkdown'
import { paintFrame, receiveFrame } from './liveFrames'

type Props = {
  agent?: string
  source: string
  streamKey: string
  exclude: () => void
  copyCode: (text: string) => Promise<unknown>
  imageLabel: string
  disabled?: boolean
  streaming: boolean
}

// Keep all animation updates inside the live bubble. The room, copy action,
// history and native Markdown renderer continue to use the original source.
export const LiveAnswer = memo(function LiveAnswer({
  source, agent, streamKey, exclude, copyCode, imageLabel, disabled = false, streaming,
}: Props) {
  const [active, setActive] = useState(() => AppState.currentState === 'active')
  const [reduced, setReduced] = useState<boolean>()
  const resumed = useRef(false)
  const previous = useRef(source)
  // The host can complete, pause for an approval or interrupt the turn
  // before the last packet drains. Never hold up those state transitions.
  const direct = !streaming || disabled || !active || reduced === true
  const [frame, setFrame] = useState(() =>
    receiveFrame(undefined, source, streamKey, performance.now(), direct),
  )

  useLayoutEffect(() => {
    const app = AppState.addEventListener('change', (state) => {
      if (state !== 'active') {
        resumed.current = true
        // Background and foreground events may arrive in a single batch.
        const now = performance.now()
        setFrame(old => receiveFrame(old, old.source, old.streamKey, now, true))
      }
      setActive(state === 'active')
    })
    let initial = true
    const update = (value: boolean) => {
      initial = false
      setReduced(value)
    }
    const motion = AccessibilityInfo.addEventListener('reduceMotionChanged', update)
    void AccessibilityInfo.isReduceMotionEnabled().then(
      value => { if (initial) update(value) },
      () => { if (initial) update(true) },
    )
    return () => {
      initial = false
      motion.remove()
      app.remove()
    }
  }, [])

  useLayoutEffect(() => {
    const flush = direct || resumed.current
    if (active && source !== previous.current) resumed.current = false
    previous.current = source
    const now = performance.now()
    setFrame(old => receiveFrame(old, source, streamKey, now, flush))
  }, [source, streamKey, active, direct])

  const running = !direct && frame.shown < frame.source.length
  useLayoutEffect(() => {
    if (!running) return
    // If the accessibility query is still unresolved, show the entire
    // snapshot on the next frame instead of starting an animation.
    if (reduced === undefined) {
      const id = requestAnimationFrame(() => {
        const now = performance.now()
        setFrame(old => receiveFrame(old, old.source, old.streamKey, now, true))
      })
      return () => cancelAnimationFrame(id)
    }
    const tick = () => {
      id = requestAnimationFrame(tick)
      const now = performance.now()
      setFrame(old => paintFrame(old, now))
    }
    let id = requestAnimationFrame(tick)
    return () => cancelAnimationFrame(id)
  }, [running, reduced])

  // A stop or a replacement can render before the previous RAF is cleaned up.
  const visible = direct || frame.streamKey !== streamKey || !source.startsWith(frame.source)
    ? source : source.slice(0, frame.shown)
  return (
    <AssistantMarkdown
      agent={agent}
      source={visible}
      exclude={exclude}
      copyCode={copyCode}
      imageLabel={imageLabel}
      streaming={streaming}
      truncated={visible.length < source.length && !/[\r\n]/.test(source[visible.length])}
    />
  )
})
