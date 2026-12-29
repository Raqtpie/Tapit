import { useEffect, useMemo, useState } from 'react'
import { ActivityIndicator, Modal, Platform, StyleSheet, Text, View, type ViewProps } from 'react-native'
import { useSafeAreaInsets } from 'react-native-safe-area-context'
import { requireNativeView } from 'expo'
import { Directory, File, Paths } from 'expo-file-system'
import type { Client, Room } from '../data/client'
import { downloadReplyFile, fileName, type FileRef, type FileTarget } from '../data/replyFiles'
import { offlinePage } from '../data/visual'
import { useCopy } from '../i18n'
import { Heading, Icon, Press, u, usePalette } from './design'

type HeightEvent = { nativeEvent: { height: number } }
const NativeDocument = Platform.OS === 'android' || Platform.OS === 'ios'
  ? requireNativeView<ViewProps & { document: string; retryLabel?: string; onHeight?: (e: HeightEvent) => void }>('TapitDocument')
  : undefined

export const hasDocument = !!NativeDocument

export function DocumentView({ body, onHeight }: { body: string; onHeight?: (h: number) => void }) {
  const p = usePalette(), t = useCopy()
  const document = useMemo(() => offlinePage(body, p.dark), [body, p.dark])
  if (!NativeDocument) return null
  return <NativeDocument document={document} style={u.fill}
    {...(Platform.OS === 'ios' ? { retryLabel: t('common.retry') } : {})}
    onHeight={({ nativeEvent: {height} }) => {
      if (Number.isFinite(height) && height > 0) onHeight?.(Math.max(48, Math.min(520, Math.ceil(height) + 2)))
    }}
  />
}

type Props = {
  client: Client; room: Room; file: FileRef; title?: string
  open: (f: FileTarget) => void; exclude: () => void
}

export function InlineVisual({ client, room, file, title, open, exclude }: Props) {
  const t = useCopy(), p = usePalette(), safe = useSafeAreaInsets()
  const [body, setBody] = useState('')
  const [height, setHeight] = useState(226)
  const [failed, setFailed] = useState(false)
  const [expanded, setExpanded] = useState(false)
  const { id, uri } = file
  const online = client.online
  useEffect(() => {
    if (!online || !room.id || !NativeDocument) return
    let disposed = false
    const current = () => !disposed && client.active === room && client.online
    const dir = new Directory(Paths.cache, 'tapit-replies', Date.now() + '-' + Math.random().toString(36).slice(2))
    const remove = () => { try { if (dir.exists) dir.delete() } catch {} }
    setFailed(false)
    async function load() {
      try {
        const name = fileName(uri)
        if (!/\.html$/i.test(name) || /[\\/:\x00-\x1f]/.test(name)) throw Error('invalid_file')
        dir.create({ intermediates: true })
        const dest = new File(dir, name)
        const size = await downloadReplyFile(room.id, {id, uri}, dest.uri, Math.min(Paths.availableDiskSpace, 4 * 1024 * 1024),
          current, q => client.downloadFile(room, q))
        if (!current() || !size || size !== dest.size) throw Error('changed_file')
        const html = await dest.text()
        if (current()) setBody(html)
      } catch {
        if (!disposed) { setBody(''); setFailed(true) }
      } finally { remove() }
    }
    void load()
    return () => { disposed = true; remove() }
  }, [client, room, id, uri, online])

  const label = title || t('files.visual')
  return <View style={{width:'100%', backgroundColor:p.surface, borderColor:p.border,
    borderWidth:StyleSheet.hairlineWidth, borderRadius:18, paddingHorizontal:14,
    paddingTop:3, paddingBottom:15, marginVertical:4, gap:4}}>
    <View style={[u.line,{gap:4,minHeight:39}]}>
      <Press compact label={label} disabled={!online} onPress={() => open({uri,ref:file})}
        style={{...u.line, minHeight:32, gap:6, flexShrink:1}}>
        <Icon icon="image" size={14} color={p.muted} />
        <Text numberOfLines={1} style={{fontSize:13,flexShrink:1,color:p.sub}}>{label}</Text>
      </Press>
      <View style={u.fill}/>
      {body && !failed ? <Press compact label={t('files.expand')} onPress={() => setExpanded(true)}
        style={{...u.center,width:40,height:39,marginRight:-10}}>
        <View style={{width:15,height:15}}>
          {[0,1,2,3].map(corner => <View key={corner} style={{
            position:'absolute',width:6,height:6,borderColor:p.sub,
            ...(corner < 2 ? {top:0,borderTopWidth:1.6} : {bottom:0,borderBottomWidth:1.6}),
            ...(corner % 2 ? {right:0,borderRightWidth:1.6} : {left:0,borderLeftWidth:1.6}),
          }}/>)}
        </View>
      </Press> : null}
    </View>
    {body && !failed ? <View onTouchStart={exclude} style={{height,backgroundColor:p.surface}}>
      <DocumentView body={body} onHeight={setHeight}/>
    </View> : failed || !online || !NativeDocument
      ? <Text style={[u.small,{color:p.muted}]}>{t(failed ? 'files.unavailable' : 'files.desktop')}</Text>
      : <View style={{...u.center,height:100}}><ActivityIndicator color={p.muted}/></View>}
    {expanded && !!body && <Modal visible presentationStyle="fullScreen" onRequestClose={() => setExpanded(false)}>
      <View style={[u.fill,{paddingTop:safe.top,paddingBottom:safe.bottom+12,paddingHorizontal:14,backgroundColor:p.surface}]}>
        <Heading title={label} back={() => setExpanded(false)}/>
        <View style={[u.fill,{paddingVertical:14}]}><DocumentView body={body}/></View>
      </View>
    </Modal>}
  </View>
}
