import { useEffect, useMemo, useState } from 'react'
import { Image, Modal, Platform, Share, Text, View } from 'react-native'
import { GalleryImage } from './GalleryImage'
import { DocumentView, hasDocument } from './Visual'
import { requireNativeModule } from 'expo'
import { Directory, File, Paths } from 'expo-file-system'
import type { Client, Room } from '../data/client'
import { CodeSpans } from './CodeSpans'
import { sourceRuns } from '../data/syntax'
import { downloadReplyFile, fileName, sourceWindow, type FileTarget } from '../data/replyFiles'
import { useCopy } from '../i18n'
import { Action, Heading, Sheet, u, usePalette } from './design'
import { useSafeAreaInsets } from 'react-native-safe-area-context'

const messages = {
  saved: 'files.saved',
  unavailable: 'files.unavailable',
  saveError: 'files.saveError',
  openError: 'files.openError',
} as const
const html = /\.html?$/i
const text =
  /^(?:dockerfile|makefile)(?:\.|$)|\.(md|mdx|txt|go|py|tsx?|jsx?|[mc][jt]s|json[cl]?|html?|s?css|sh|bash|zsh|yml|yaml|ini|toml|sql|log|csv|rs|java|kts?|swift|cc|cpp|c|h|hpp|cs|m|mm|rb|php|xml|patch|diff|vue|svelte|dart|lua|graphql|proto|ps1)$/i
const image = /\.(png|webp|gif|jpe?g)$/i
const media = /\.(m(p[34]|4[av]|ov)|webm|wav|pdf|ogg)$/i
type Props = { client: Client; room: Room; target: FileTarget; close: () => void }

function sizeLabel(size: number) {
  if (size < 1024) return size + ' B'
  return size < 1048576 ? Math.ceil(size / 1024) + ' KB' : (size / 1048576).toFixed(1) + ' MB'
}

export function FileSheet(props: Props) {
  const { gallery, index = 0 } = props.target
  const [page, setPage] = useState(index)
  if (!gallery?.[page]) return <FileContent {...props} />
  const ref = gallery[page]
  return <Modal visible presentationStyle="fullScreen" onRequestClose={props.close}>
    <FileContent key={page + ref.id} {...props} target={{ uri: ref.uri, ref, gallery, index: page }} select={setPage} />
  </Modal>
}

function FileContent({ client, room, target, close, select }: Props & { select?: (page: number) => void }) {
  const p = usePalette(),
    t = useCopy(),
    safe = useSafeAreaInsets()
  const [loaded, setLoaded] = useState<{ file: File; body?: string }>()
  const [received, setReceived] = useState({ bytes: 0, size: 0 })
  const [saving, setSaving] = useState(false)
  const [preview, setPreview] = useState(false)
  const [source, setSource] = useState(false)
  const [status, setStatus] = useState<'saved' | 'saveError' | 'openError' | 'unavailable'>()
  const name = fileName(target.uri)
  const ref = target.ref
  useEffect(() => {
    if (!ref) {
      setStatus('unavailable')
      return
    }
    let disposed = false
    const current = () => !disposed && client.active === room && client.online
    const dir = new Directory(
      Paths.cache,
      'tapit-replies',
      Date.now() + '-' + Math.random().toString(36).slice(2),
    )
    const remove = () => {
      try {
        if (dir.exists) dir.delete()
      } catch {}
    }
    async function load() {
      try {
        if (!name || /[\/\\:\x00-\x1f]/.test(name) || name === '.' || name === '..') throw Error('unavailable')
        dir.create({ intermediates: true })
        const file = new File(dir, name)
        const size = await downloadReplyFile(
          room.id,
          ref!,
          file.uri,
          Paths.availableDiskSpace,
          current,
          (q) => client.downloadFile(room, q),
          (bytes, total) => {
            if (!disposed) setReceived({ bytes, size: total })
          },
        )
        if (file.size !== size || !current()) throw Error('unavailable')
        const body = text.test(name) && size <= 4 * 1024 * 1024 ? await file.text() : undefined
        if (!disposed) setLoaded({ file, body })
      } catch {
        remove()
        if (!disposed) setStatus('unavailable')
      } finally {
        if (disposed) remove()
      }
    }
    void load()
    return () => {
      disposed = true
      remove()
    }
  }, [client, room, ref, name])

  const save = async () => {
    if (!loaded || saving) return
    setSaving(true)
    try {
      if (Platform.OS === 'android' && Platform.Version < 29) {
        const folder = await Directory.pickDirectoryAsync()
        await loaded.file.copy(folder)
        setStatus('saved')
      } else if (Platform.OS === 'android') {
        await requireNativeModule<{ saveDownload: (uri: string) => Promise<void> }>(
          'TapitDocument',
        ).saveDownload(loaded.file.uri)
        setStatus('saved')
      } else {
        await Share.share({ url: loaded.file.uri })
      }
    } catch {
      setStatus('saveError')
    } finally {
      setSaving(false)
    }
  }
  const isPreviewable = html.test(name) && !!hasDocument && !!loaded?.body
  const lines = useMemo(
    () =>
      loaded?.body !== undefined && (!isPreviewable || source)
        ? sourceWindow(loaded.body, target.uri)
        : undefined,
    [loaded?.body, target.uri, isPreviewable, source],
  )
  const syntax = useMemo(() => lines && sourceRuns(lines, name), [lines, name])
  if (select && target.gallery && target.index !== undefined) {
    const page = target.index, count = target.gallery.length
    const move = (delta: number) => {
      if (!saving && page + delta >= 0 && page + delta < count) select(page + delta)
    }
    return <View style={[u.fill, { paddingTop: safe.top, paddingBottom: safe.bottom, backgroundColor: p.canvas }]}>
      <Heading title={(page + 1) + ' / ' + count} back={close} />
      {loaded ? <GalleryImage uri={loaded.file.uri} move={move} /> :
        <View style={[u.fill, u.center]}>
          {!status && <Text style={[u.note, {color: p.muted}]}>{t('files.loading')} {sizeLabel(received.bytes)} / {sizeLabel(received.size)}</Text>}
        </View>}
      {!!status && <Text style={[u.note, {padding: 12, textAlign: 'center', color: status === 'saved' ? p.live : p.warn}]}>
        {t(messages[status])}
      </Text>}
      <View style={[u.line, {justifyContent: 'space-around', paddingVertical: 10}]}>
        {count > 1 && <Action kind="bare" text={t('timeline.previousImage')} disabled={saving || page === 0} onPress={() => move(-1)} />}
        <Action kind="soft" text={t(Platform.OS === 'android' ? 'files.save' : 'files.share')} disabled={!loaded || saving} onPress={() => void save()} />
        {count > 1 && <Action kind="bare" text={t('timeline.nextImage')} disabled={saving || page === count - 1} onPress={() => move(1)} />}
      </View>
    </View>
  }
  if (preview && hasDocument && loaded?.body)
    return (
      <Modal visible presentationStyle="fullScreen" onRequestClose={() => setPreview(false)}>
        <View
          style={[
            u.fill,
            { paddingTop: safe.top, paddingBottom: safe.bottom, backgroundColor: p.canvas },
          ]}
        >
          <Heading title={name} back={() => setPreview(false)} />
          <DocumentView body={loaded.body} />
        </View>
      </Modal>
    )
  return (
    <Sheet title={name || t('files.visual')} close={close}>
      {status && (
        <Text style={[u.note, { color: status === 'saved' ? p.live : p.warn }]}>
          {t(messages[status])}
        </Text>
      )}
      {!loaded && !status && (
        <Text style={[u.note, { color: p.sub }]}>
          {t('files.loading')} {sizeLabel(received.bytes)} / {sizeLabel(received.size)}
        </Text>
      )}
      {loaded && (
        <>
          <View style={u.line}>
            <Text style={[u.fill, u.small, { color: p.muted }]}>{sizeLabel(received.size)}</Text>
            {html.test(name) && hasDocument && !!loaded.body && (
              <Action kind="soft" text={t('files.preview')} onPress={() => setPreview(true)} />
            )}
            {media.test(name) && (
              <Action
                kind="soft"
                text={t('files.open')}
                onPress={() => {
                  void loaded.file.preview().catch(() => setStatus('openError'))
                }}
              />
            )}
            <Action
              kind="main"
              disabled={saving || status === 'saved'}
              text={t(Platform.OS === 'android' ? 'files.save' : 'files.share')}
              onPress={() => void save()}
            />
          </View>
          {image.test(name) && (
            <Image
              source={{ uri: loaded.file.uri }}
              style={{ width: '100%', height: 340 }}
              resizeMode="contain"
            />
          )}
          {isPreviewable && (
            <Action
              kind="bare"
              text={source ? t('files.hideSource') : t('files.source')}
              onPress={() => setSource(!source)}
            />
          )}
          {!!lines && (
            <View style={{ backgroundColor: p.code, borderRadius: 12, padding: 8 }}>
              {(lines.length >= 160 || lines[0]?.number > 1) && (
                <Text style={[u.small, { color: p.muted }]}>{t('files.range')}</Text>
              )}
              {lines.map((line, i) => (
                <View
                  key={line.number}
                  style={{
                    flexDirection: 'row',
                    backgroundColor: line.marked ? p.infoBg : undefined,
                    paddingVertical: 2,
                  }}
                >
                  <Text
                    style={[
                      u.mono,
                      {
                        color: line.marked ? p.info : p.muted,
                        minWidth: 36,
                        paddingRight: 5,
                        fontSize: 12,
                      },
                    ]}
                  >
                    {line.number}
                  </Text>
                  <Text selectable style={[u.fill, u.mono, { color: p.text, fontSize: 12 }]}>
                    {syntax?.[i] ? <CodeSpans runs={syntax[i]} /> : line.text}
                  </Text>
                </View>
              ))}
            </View>
          )}
        </>
      )}
    </Sheet>
  )
}
