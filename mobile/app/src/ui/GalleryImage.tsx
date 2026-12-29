import { useMemo, useRef, useState } from 'react'
import { Image, PanResponder, View, type GestureResponderEvent } from 'react-native'
import { u } from './design'

const origin = { scale: 1, x: 0, y: 0 }

function fingers({ nativeEvent: { touches } }: GestureResponderEvent) {
  const [a, b] = touches
  return {
    x: a?.pageX ?? 0, y: a?.pageY ?? 0,
    distance: a && b ? Math.hypot(b.pageX - a.pageX, b.pageY - a.pageY) : 0,
  }
}

// A single responder owns the viewport. Pinch and pan never turn a page.
// Local file lifetime is owned by the currently visible FileContent.
export function GalleryImage({ uri, move }: { uri: string; move: (delta: number) => void }) {
  const [position, set] = useState(origin)
  const bounds = useRef({ width: 0, height: 0 })
  const start = useRef({ touch: { x: 0, y: 0, distance: 0 }, position: origin, pinch: false })
  const lastTap = useRef(0)
  const current = useRef(origin)
  const navigate = useRef(move)
  navigate.current = move
  const responder = useMemo(() => {
    const clamp = (d: number, max: number) => Math.max(-max, Math.min(d, max))
    const adjust = (scale: number, x: number, y: number) => {
      const { width, height } = bounds.current
      current.current = { scale, x: clamp(x, width * (scale - 1) / 2), y: clamp(y, height * (scale - 1) / 2) }
      set(current.current)
    }
    return PanResponder.create({
      onStartShouldSetPanResponder: () => true,
      onMoveShouldSetPanResponder: () => true,
      onPanResponderTerminationRequest: () => false,
      onPanResponderGrant: e => {
        const touch = fingers(e)
        start.current = { touch, position: current.current, pinch: !!touch.distance }
      },
      onPanResponderMove: (e, {dx, dy}) => {
        const now = fingers(e), prev = start.current
        if (now.distance) {
          if (!prev.touch.distance) { start.current = { touch: now, position: current.current, pinch: true }; return }
          const scale = Math.min(5, Math.max(1, prev.position.scale * now.distance / prev.touch.distance))
          adjust(scale, prev.position.x, prev.position.y)
        } else if (!prev.pinch && prev.position.scale > 1) {
          adjust(prev.position.scale, prev.position.x + dx, prev.position.y + dy)
        }
      },
      onPanResponderRelease: (e, {dx, dy}) => {
        if (start.current.pinch) { lastTap.current = 0; return }
        if (current.current.scale === 1 && Math.abs(dx) > 48 && Math.abs(dx) > 1.5 * Math.abs(dy)) {
          lastTap.current = 0
          navigate.current(dx < 0 ? 1 : -1)
        } else if (Math.hypot(dx, dy) < 10) {
          if (Date.now() - lastTap.current < 300) {
            const { width, height } = bounds.current
            if (current.current.scale > 1) adjust(1, 0, 0)
            else adjust(2.5, (width / 2 - e.nativeEvent.locationX) * 1.5, (height / 2 - e.nativeEvent.locationY) * 1.5)
            lastTap.current = 0
          } else lastTap.current = Date.now()
        }
      },
    })
  }, [])
  return <View style={[u.fill, { overflow: 'hidden' }]}
    onLayout={e => { bounds.current = e.nativeEvent.layout }}
    {...responder.panHandlers}>
    <Image pointerEvents="none" resizeMode="contain" source={{ uri }} style={[u.fill, { width: '100%',
      transform: [{ translateX: position.x }, { translateY: position.y }, { scale: position.scale }] }]} />
  </View>
}
