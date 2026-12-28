import { requireNativeView } from 'expo'
import { Modal, View, Text, type ViewProps } from 'react-native'
import { useSafeAreaInsets } from 'react-native-safe-area-context'
import { useCopy } from '../i18n.ts'
import { Action, Heading, u, usePalette } from './design'

type Result = { ticket?: string; error?: string }
const Preview = requireNativeView<ViewProps & {
  onResult: (e: {nativeEvent: Result}) => void
}>('TapitCore')

export function Scanner({ finish }: { finish: (r: Result) => void }) {
  const p = usePalette()
  const t = useCopy()
  const safe = useSafeAreaInsets()
  const cancel = () => finish({error:'cancelled'})
  return (
    <Modal visible presentationStyle="fullScreen" onRequestClose={cancel}>
      <View style={[u.fill, {backgroundColor:p.canvas, paddingTop:safe.top, paddingBottom:safe.bottom+18}]}>
        <Heading title={t('home.addDevice')} borderless closeRight={cancel} />
        <View style={[u.fill, u.center, {paddingHorizontal:24, gap:16}]}>
          <View style={{width:'100%', maxWidth:310, aspectRatio:1, flexShrink:1, overflow:'hidden', borderRadius:24}}>
            <Preview style={u.fill} onResult={e => finish(e.nativeEvent)} />
            <View pointerEvents="none" style={{height:2,left:24,right:24,top:'50%',position:'absolute',backgroundColor:p.live}}/>
          </View>
          <Text style={[u.title,{color:p.text,fontSize:24}]}>{t('pair.scanQr')}</Text>
          <Text style={[u.note,{color:p.sub,textAlign:'center'}]}>{t('pair.centerQr')}</Text>
        </View>
        <Action style={{marginHorizontal:24}} text={t('common.cancel')} onPress={cancel} />
      </View>
    </Modal>
  )
}
