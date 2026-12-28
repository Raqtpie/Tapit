import { useEffect, useMemo, useRef } from 'react'
import { Animated, AppState, Easing, Keyboard, PanResponder } from 'react-native'
import { drawerGesture } from './drawerGesture'

const ease = Easing.bezier(0.22, 1, 0.36, 1)

// PanResponder produces JS touch samples. Make the graph native before the
// first drag so each new sample only writes one value, including on cold open.
export function useChatDrawers(width: number, blocked: boolean) {
  const options = useRef({ width, blocked })
  options.current = { width, blocked }

  const controller = useMemo(() => {
    const progress = new Animated.Value(0, { useNativeDriver: true })
    const shift = new Animated.Value(0, { useNativeDriver: true })
    const motion = {
      transform: [
        { translateX: Animated.multiply(progress, shift) },
        { scale: progress.interpolate({ inputRange: [0, 1], outputRange: [1, 0.968] }) },
      ],
    }
    const gesture = drawerGesture({
      select: (side) => {
        Keyboard.dismiss()
        shift.setValue(side === 'left' ? 62 : -54)
      },
      paint: value => progress.setValue(value),
      stop: read => progress.stopAnimation(read),
      animate: (toValue, duration, done) => {
        Animated.timing(progress, { toValue, duration, easing: ease, useNativeDriver: true })
          .start(({ finished }) => { if (finished) done() })
      },
    }, () => options.current)
    const pan = PanResponder.create({
      onStartShouldSetPanResponderCapture: ({ nativeEvent }) => {
        gesture.begin(nativeEvent)
        return false
      },
      onMoveShouldSetPanResponderCapture: ({ nativeEvent }) => gesture.capture(nativeEvent),
      onPanResponderGrant: gesture.grant,
      onPanResponderStart: ({ nativeEvent }) => {
        if (nativeEvent.touches.length !== 1) gesture.cancel()
      },
      onPanResponderMove: ({ nativeEvent }) => gesture.move(nativeEvent),
      onPanResponderRelease: ({ nativeEvent }) => gesture.release(nativeEvent.pageX),
      onPanResponderTerminationRequest: () => false,
      onPanResponderReject: gesture.cancel,
      onPanResponderTerminate: gesture.cancel,
    })
    return { ...gesture, progress, motion, pan }
  }, [])

  useEffect(() => {
    const sub = AppState.addEventListener('change', (state) => {
      if (state !== 'active') controller.cancel()
    })
    return () => {
      sub.remove()
      controller.dispose()
    }
  }, [controller])
  useEffect(() => {
    if (blocked) controller.cancel()
  }, [blocked, controller])
  return { ...controller, width }
}
