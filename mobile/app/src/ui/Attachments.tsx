import { pendingSteer } from '../data/steerEcho'
import { useEffect, useState } from 'react'
import { ActivityIndicator, Image, ScrollView, Text, View } from 'react-native'
import { Directory, File, Paths } from 'expo-file-system'
import { useStore } from 'zustand'
import type { Client, Room } from '../data/client'
import { deliveredName, downloadReplyFile, fileName, type FileRef, type FileTarget } from '../data/replyFiles'
import { useCopy } from '../i18n'
import { InlineVisual } from './Visual'
import { Icon, Press, usePalette, u } from './design'

type Props = { c: Client; r: Room }
type Open = (file: FileTarget) => void
const imageName = /\.(png|jpe?g|gif|webp|heic)$/i
export const thumbnailSize = { width: 66, height: 94 }

export function SentFiles({ names }: { names: string[] }) {
  const p = usePalette()
  return <View style={{ maxWidth: '86%', gap: 5 }}>
    {names.map((name,index) => <View key={index} style={{ ...u.line, backgroundColor: p.surface,
      alignSelf: 'flex-end', paddingHorizontal: 12, paddingVertical: 9, borderRadius: 13 }}>
      <Icon icon={imageName.test(name) ? 'image' : 'file'} size={16} color={p.sub} />
      <Text ellipsizeMode="middle" numberOfLines={1} style={{ ...u.note, color: p.text, flexShrink: 1 }}>{name}</Text>
    </View>)}
  </View>
}

export function AttachmentStrip({ c, r }: Props) {
  const p = usePalette(), t = useCopy()
  const immediate = useStore(c.store, s => s.preferences.midTurn === 'steer')
  const steer = pendingSteer(r)
  const visible = !!r.attachments?.length && (!steer || !!steer.item) && !r.sendingDraft && (!!r.id || !r.outgoing)
  if (!visible && !r.picking && !r.uploadError) return null
  return <View style={{ gap: 5 }}>
    {r.picking && <ActivityIndicator color={p.muted} />}
    {visible && <ScrollView horizontal keyboardShouldPersistTaps="handled" showsHorizontalScrollIndicator={false}
      contentContainerStyle={{ gap: 7 }} style={{ flexGrow: 0 }}>
      {r.attachments?.map(f => <View key={f.id} style={{ ...u.line, backgroundColor: p.code, borderRadius: 13, paddingLeft: 10, gap: 6 }}>
        <Icon icon={f.media_type.startsWith('image/') ? 'image' : 'file'} size={16} color={p.sub} />
        <View style={{ maxWidth: 160, paddingVertical: 6 }}>
          <Text ellipsizeMode="middle" numberOfLines={1} style={{ fontSize: 13, fontWeight: '500', color: p.text }}>{f.name}</Text>
          <Text style={{ color: p.muted, fontSize: 11 }}>{f.size < 1024 ? f.size + ' B' :
            f.size < 1048576 ? Math.ceil(f.size / 1024) + ' KiB' : (f.size / 1048576).toFixed(1) + ' MiB'}</Text>
        </View>
        <Press compact label={t('upload.remove', { name: f.name })} style={{ ...u.center, width: 34, height: 40 }}
          disabled={!c.canEdit(r)} onPress={() => c.uploads.remove(r,f)}>
          <Icon icon="close" color={p.sub} size={14} />
        </Press>
      </View>)}
    </ScrollView>}
    {visible && r.phase === 'running' && !r.action && (
      <Text style={[u.small, {color:p.sub}]}>{t(immediate && c.canSteer(r) ? 'upload.steer' : 'upload.inQueue')}</Text>
    )}
    {r.uploadError && <Text accessibilityLiveRegion="polite" style={[u.small, {color:p.caution}]}>{t(r.uploadError)}</Text>}
  </View>
}

export function UploadStatus({ c,r }: Props) {
  const p = usePalette(), t = useCopy()
  if (!r.upload) return null
  return <View style={{ ...u.line, alignSelf: 'flex-end', padding: 4 }}>
    <ActivityIndicator size="small" color={p.sub} />
    <Text style={[u.small, { color:p.sub }]}>{t('upload.progress', { percent:r.upload.percent })}</Text>
    <Press compact label={t('upload.cancel')} disabled={r.upload.cancelled} hitSlop={6} onPress={() => c.uploads.cancel(r)}>
      <Icon icon="close" color={p.sub} size={15} />
    </Press>
  </View>
}

// Only opaque references supplied by the authenticated history API are used.
// Do not turn message text, pasted paths or ordinary URLs into image requests.
export function UploadedImage({ c,r,id,uri,open,thumbnail }: Props & FileRef & { open: Open; thumbnail?: string }) {
  const p = usePalette(), t = useCopy()
  const [source, setSource] = useState<string>()
  const [failed, setFailed] = useState(false)
  const generated = uri.startsWith('tapit-output:///generated-')
  const [ratio, setRatio] = useState(1)
  const online = c.online
  useEffect(() => {
    if (!online || !r.id) return
    let disposed = false
    const dir = new Directory(Paths.cache, 'tapit-replies', Date.now() + '-' + Math.random().toString(36).slice(2))
    const remove = () => { try { if (dir.exists) dir.delete() } catch {} }
    const current = () => !disposed && c.active === r && c.online
    setFailed(false)
    setSource(undefined)
    async function load() {
      try {
        const targetName = fileName(uri)
        if (!targetName || /[\/\\:\x00-\x1f]/.test(targetName) || targetName === '.' || targetName === '..') throw Error('cancelled')
        dir.create({ intermediates: true })
        const file = new File(dir, targetName)
        const total = await downloadReplyFile(
          r.id,
          { id, uri },
          file.uri,
          Math.min(Paths.availableDiskSpace, 16 * 1024 * 1024),
          current,
          (q) => c.downloadFile(r, q),
        )
        if (!current() || file.size !== total) throw Error('cancelled')
        setSource(file.uri)
      } catch {
        remove()
        if (!disposed) setFailed(true)
      } finally {
        if (disposed) remove()
      }
    }
    void load()
    return () => { disposed = true; remove() }
  }, [c, r, id, uri, online])
  return <Press compact label={thumbnail ?? t('chat.message.image')} onPress={() => open({uri, ref:{uri,id}})}
      disabled={!online || (!thumbnail && !source && !failed)}
      style={{ ...u.center, borderRadius: thumbnail ? 9 : 14, overflow: 'hidden', ...(thumbnail ? { ...thumbnailSize, borderWidth: 0.5, borderColor: p.border } : generated ? {width:'100%', aspectRatio:failed ? undefined : ratio, height:failed ? 48 : undefined} : {width:180, height:failed ? 48 : 166}), backgroundColor:p.bubble }}>
    {failed ? <Icon icon="image" size={20} color={p.muted} /> : source
      ? <Image source={{uri:source}} style={{width:'100%',height:'100%'}} resizeMode="contain" onLoad={({nativeEvent:{source: img}}) => {
          if (generated && img.width && img.height) setRatio(Math.min(3, Math.max(0.65, img.width / img.height)))
        }} onError={() => setFailed(true)} />
      : <ActivityIndicator color={p.muted} />}
  </Press>
}

export function UploadedImages({c,r,files,open}: Props & {files: FileRef[];open:Open}) {
  return <>{files.map((f,i) => /^tapit-image:\/\/\/image-\d+\.(jpg|png|webp|gif)$/.test(f.uri)
    ? <UploadedImage key={i+'-'+f.id} c={c} r={r} {...f} open={open} /> : null)}</>
}

export function DeliveredFiles({ c, r, files, open, exclude }: Props & { files: FileRef[]; open: Open; exclude: () => void }) {
  const p = usePalette()
  return <>{files.map((ref, index) => {
    if (r.agent === 'cc' && /^tapit-visual:\/\/\/visual-\d+\.html$/.test(ref.uri))
      return <InlineVisual key={index+'-'+ref.id} client={c} room={r} file={ref} open={open} exclude={exclude}/>
    const name = deliveredName(ref)
    if (!name) return null
    if (imageName.test(name)) return <UploadedImage key={index+'-'+ref.id} c={c} r={r} {...ref} open={open} />
    return <Press key={ref.id} compact label={name} disabled={!c.online}
        onPress={() => open({ uri: ref.uri, ref })}
        style={{ ...u.line, gap: 5, paddingVertical: 8, maxWidth: '100%' }}>
      <Icon icon="file" size={16} color={p.info} />
      <Text numberOfLines={2} style={{color:p.info,flexShrink:1}}>{name}</Text>
    </Press>
  })}</>
}
