import { useEffect, useRef, useSyncExternalStore, type ReactNode, type RefObject } from 'react'
import { Animated, BackHandler, StyleSheet, View } from 'react-native'
import { drawerWidth } from './chatInteraction'
import type { useChatDrawers } from './useChatDrawers'

export type DrawerBack = RefObject<(() => void) | undefined>
type Panel = { left: boolean; width: number; progress: Animated.Value; close: () => void; back: DrawerBack }

// Keep the responder above both layers throughout a drag. The chat subtree
// remains the same React element when this host alone changes sides.
export function ChatDrawerHost({ drawer, renderDrawer, children }: {
  drawer: ReturnType<typeof useChatDrawers>
  renderDrawer: (props: Panel) => ReactNode
  children: ReactNode
}) {
  const { dismiss, progress, width } = drawer
  const back = useRef<(() => void) | undefined>(undefined)
  const side = useSyncExternalStore(drawer.subscribe, drawer.snapshot)
  useEffect(() => {
    if (!side) return
    const sub = BackHandler.addEventListener('hardwareBackPress', () => {
      if (back.current) back.current()
      else dismiss()
      return true
    })
    return () => sub.remove()
  }, [side, dismiss])

  return (
    <View style={styles.clip} {...drawer.pan.panHandlers}>
      <Animated.View
        style={[styles.chat, drawer.motion]}
        renderToHardwareTextureAndroid={!!side}
        shouldRasterizeIOS={!!side}
        pointerEvents={side ? 'none' : 'auto'}
        accessibilityElementsHidden={!!side}
        importantForAccessibility={side ? 'no-hide-descendants' : 'auto'}
      >
        {children}
      </Animated.View>
      {side && renderDrawer({ left: side === 'left', width: drawerWidth(width, side), progress, close: dismiss, back })}
    </View>
  )
}

const styles = StyleSheet.create({
  clip: { flex: 1, minWidth: 0, overflow: 'hidden' },
  chat: { flex: 1, minWidth: 0 },
})
