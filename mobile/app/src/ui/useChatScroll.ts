import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Keyboard, type FlatList, type GestureResponderEvent, type LayoutChangeEvent, type NativeScrollEvent, type NativeSyntheticEvent } from 'react-native'
import type { Entry, Room } from '../data/client'
import { previewText } from '../data/session'
import { historyHeader, HistoryPages, TranscriptPosition, transcriptRows, turnInsets, type SentTurn } from './chatScroll'
import type { MessageHold } from './chatInteraction'

type ScrollEvent = NativeSyntheticEvent<NativeScrollEvent>
const preserveReadingPosition = { minIndexForVisible: 0 }

export function useChatScroll(
  r: Room,
  hold: MessageHold,
  messages = r.history,
  hasChanges = false,
  loadOlder?: (before: number) => Promise<void>,
) {
  const list = useRef<FlatList<Entry>>(null)
  const load = useRef(loadOlder)
  useLayoutEffect(() => { load.current = loadOlder }, [loadOlder])
  const [failed, setFailed] = useState<Entry[]>()
  const [jump, setJump] = useState(false)
  const [paused, setPaused] = useState(r.readingOffset !== undefined)
  const [viewport, setViewport] = useState(0)
  const [sent, setSent] = useState<SentTurn>()
  const { turn } = r
  const outgoing = previewText(r)
  const { rows, tail, anchor } = useMemo(
    () => transcriptRows(messages, outgoing, turn, sent),
    [messages, outgoing, turn, sent],
  )
  useLayoutEffect(() => {
    if (anchor !== sent) setSent(anchor)
  }, [anchor, sent])
  const { turnHeight, bottomInset } = turnInsets(viewport, !!anchor, hasChanges)
  const controls = useMemo(() => {
    const pos = new TranscriptPosition()
    const pages = new HistoryPages()
    let frame: number | undefined
    let check: ReturnType<typeof setTimeout> | undefined
    let jumping = false
    let height = 0, content = 0, offset = 0
    let restore = r.readingOffset
    if (restore !== undefined) pos.older()
    const distance = () => Math.max(0, content - height - offset)
    const update = () => {
      setPaused(!pos.following)
      setJump(pos.jump)
    }
    const cancel = () => {
      if (frame !== undefined) cancelAnimationFrame(frame)
      if (check !== undefined) clearTimeout(check)
      frame = check = undefined
      jumping = false
      restore = undefined
    }
    // Use the native end (including the footer), not an estimate based on item heights.
    const bottom = (animated: boolean) => {
      if (pos.following) list.current?.getScrollResponder()?.scrollToEnd({ animated })
    }
    const layout = () => {
      // Related chats remount their parent's list. Wait for both native
      // dimensions and let a new gesture take precedence over restoration.
      if (restore !== undefined && height && content) {
        if (frame === undefined) frame = requestAnimationFrame(() => {
          frame = undefined
          if (restore === undefined) return
          offset = Math.min(restore, Math.max(0, content - height))
          list.current?.scrollToOffset({ offset, animated: false })
          if (offset === restore) restore = undefined
          pos.distance = distance()
          update()
        })
        if (check !== undefined) clearTimeout(check)
        check = setTimeout(() => { restore = undefined }, 140)
        return
      }
      if (!pos.following || jumping) return
      // Coalesce streaming layouts without postponing a pending frame.
      if (frame === undefined) frame = requestAnimationFrame(() => {
        frame = undefined
        bottom(false)
      })
      // A virtualized list can finish measuring the final rows a frame later.
      if (check !== undefined) clearTimeout(check)
      check = setTimeout(() => bottom(false), 140)
    }
    const follow = (animated = false) => {
      cancel()
      pages.stop()
      pos.latest()
      update()
      if (animated) {
        jumping = true
        bottom(true)
        check = setTimeout(() => {
          jumping = false
          bottom(false)
        }, 380)
      } else layout()
    }
    const older = () => {
      hold.cancel()
      cancel()
      pos.older()
      update()
    }
    const page = async (retry = false) => {
      if (!load.current) return
      const request = pages.begin(r, retry)
      if (!request) return
      older()
      setFailed(undefined)
      try {
        await load.current(request.before)
      } catch {
        // A rejected transport and a resolved no-progress read share the
        // same guarded retry. Never replay either on layout.
      }
      const failure = pages.finish(r, request)
      if (failure) setFailed(failure)
    }
    const scroll = ({ nativeEvent: e }: ScrollEvent) => {
      const prior = offset
      if (Math.abs(e.contentOffset.y - offset) > 0.5) hold.cancel()
      content = e.contentSize.height
      height = e.layoutMeasurement.height
      offset = e.contentOffset.y
      pos.distance = distance()
      setJump(pos.jump)
      if (pages.approaching(prior, offset, height)) void page()
    }
    const settle = (event: ScrollEvent) => {
      scroll(event)
      pos.settle(pos.distance)
      update()
    }
    const resize = () => {
      // During a manual read, a growing reply may not fire another onScroll.
      pos.distance = distance()
      setJump(pos.jump)
      layout()
    }
    const events = {
      onLayout: ({ nativeEvent }: LayoutChangeEvent) => {
        height = nativeEvent.layout.height
        setViewport(height)
        resize()
      },
      onContentSizeChange: (_: number, next: number) => {
        content = next
        resize()
      },
      // On Android a short list can receive touch events without scrolling.
      onTouchStart: ({ nativeEvent: e }: GestureResponderEvent) => {
        pages.touch(e.pageX, e.pageY, e.touches.length)
      },
      onTouchMove: ({ nativeEvent: e }: GestureResponderEvent) => {
        if (pages.pull(e.pageX, e.pageY, e.touches.length, offset)) void page()
      },
      onScrollBeginDrag: (event: ScrollEvent) => {
        hold.cancel()
        cancel()
        if (pages.drag()) pos.beginDrag()
        scroll(event)
        // The native responder can take over before a touch move, with
        // no subsequent offset change when already clamped at the top.
        if (height > 0 && offset <= 1) void page()
        update()
      },
      onScrollEndDrag: (event: ScrollEvent) => {
        settle(event)
        pages.release()
      },
      onMomentumScrollBegin: () => {
        pages.momentum()
        pos.beginMomentum()
        if (!pos.following) cancel()
        update()
      },
      onMomentumScrollEnd: (event: ScrollEvent) => {
        settle(event)
        pages.stop()
      },
      onScroll: scroll,
    }
    return {
      pos,
      events,
      layout,
      follow,
      cancel,
      older,
      retryOlder: () => { void page(true) },
      dispose: () => {
        r.readingOffset = pos.following ? undefined : restore ?? Math.max(0, offset)
        cancel()
        pages.dispose()
      },
      measureActions: (height: number, y = 0) => {
        pos.measureActions(height, y)
        setJump(pos.jump)
      },
      measureTurn: (height: number) => {
        pos.measureTurn(height)
        setJump(pos.jump)
      },
    }
  }, [hold, r])
  useLayoutEffect(() => {
    controls.measureTurn(turnHeight)
  }, [controls, turnHeight])
  useEffect(() => {
    const show = Keyboard.addListener('keyboardDidShow', controls.layout)
    const hide = Keyboard.addListener('keyboardDidHide', controls.layout)
    return () => {
      show.remove()
      hide.remove()
      controls.dispose()
    }
  }, [controls])
  useEffect(() => {
    controls.layout()
  }, [controls, turn, r.phase, outgoing, r.history, r.steers, turnHeight, bottomInset])
  return {
    list, jump, rows, tail, turnHeight, bottomInset,
    header: historyHeader(r, !!loadOlder, failed),
    maintainVisibleContentPosition: paused ? preserveReadingPosition : undefined,
    ...controls,
  }
}
