import { requireNativeModule } from 'expo'
import { Platform } from 'react-native'
import AsyncStorage from '@react-native-async-storage/async-storage'
import * as Clipboard from 'expo-clipboard'
import * as Haptics from 'expo-haptics'
import * as ImagePicker from 'expo-image-picker'
import { File, Paths } from 'expo-file-system'
import { localData } from './localData'
import type { PushBridge } from './push'
import type { Upload } from './uploads'
import type { Bridge, Json } from './client'

const native = requireNativeModule<PushBridge & {
  addListener(event: 'onNetworkChange', listener: () => void): { remove(): void }
  appVersion: string
  pickUploads(): Promise<Upload[]>
  stageImage(uri: string, name: string, mediaType: string): Promise<Upload>
  newUploadId(): Promise<string>
  uploadBlock(id: string, offset: number): Promise<string>
  dropUpload(id: string): Promise<void>
  requestCameraPermission(): Promise<{ granted: boolean }>
  call(command: string): Promise<string>
}>('TapitCore')
export const appVersion = native.appVersion
export const watchNetwork = (changed: () => void) => native.addListener('onNetworkChange', changed)
export const requestCameraPermission = async () => (await native.requestCameraPermission()).granted
const ui = localData(AsyncStorage)

async function call(cmd: Json): Promise<Json> {
  const result = JSON.parse(await native.call(JSON.stringify(cmd)))
  if (result.error) throw new Error(result.error)
  return result
}

// iOS APIs may spell the same sandbox as /var or /private/var. Normalize
// just that alias when comparing paths. Pass the original URI to native.
function cacheLocation(uri: string) {
  return Platform.OS === 'ios' ? uri.replace(/^file:\/\/\/private\/var\//, 'file:///var/') : uri
}

async function readPhoto() {
  const picker = await ImagePicker.launchImageLibraryAsync({
    mediaTypes: ['images'], allowsEditing: false, allowsMultipleSelection: false,
    quality: 1, base64: false, exif: false,
  })
  if (picker.canceled) throw Error('cancelled')
  const uri = picker.assets[0]?.uri
  const prefix = cacheLocation(Paths.cache.uri).replace(/\/?$/, '/')
  const pickerRoot = prefix + 'ImagePicker/'
  const location = uri && cacheLocation(uri)
  if (!location || !location.startsWith(pickerRoot) || !/^[a-z0-9_-]+\.[a-z0-9]+$/i.test(location.slice(pickerRoot.length)))
    throw Error('invalid_invite')
  const image = new File(uri)
  try {
    return await call({op:'inspect',uri})
  } finally {
    // Delete only the newly generated cache copy. Never modify the source photo.
    try {
      if (cacheLocation(image.uri) === location && image.exists) image.delete()
    } catch {
      // A cache eviction race must not mask the result of inspection.
    }
  }
}

async function chooseUploads(source: unknown): Promise<Upload[]> {
  // UIKit needs to finish dismissing the add sheet before presenting its picker.
  if (Platform.OS === 'ios') await new Promise(resolve => setTimeout(resolve, 300))
  if (source === 'file') return native.pickUploads()
  if (source !== 'image' && source !== 'camera') throw Error('invalid_picker')
  const opts: ImagePicker.ImagePickerOptions = {
    mediaTypes: ['images'], quality: 1, allowsEditing: false, base64: false, exif: false,
  }
  if (source === 'camera' && !await requestCameraPermission()) throw Error('camera_denied')
  const picker = source === 'camera'
    ? await ImagePicker.launchCameraAsync(opts)
    : await ImagePicker.launchImageLibraryAsync({ ...opts, allowsMultipleSelection: true, selectionLimit: 16 })
  if (picker.canceled) return []
  const staged: Upload[] = []
  const root = cacheLocation(Paths.cache.uri).replace(/\/?$/, '/') + 'ImagePicker/'
  try {
    let size = 0
    for (const asset of picker.assets) {
      const next = await native.stageImage(asset.uri, asset.fileName ?? '', asset.mimeType ?? '')
      staged.push(next)
      size += next.size
      if (size > 128 * 1024 * 1024) throw Error('too_large')
    }
    return staged
  } catch (e) {
    await Promise.allSettled(staged.map(file => native.dropUpload(file.id)))
    throw e
  } finally {
    // Only Expo's generated copies. Never remove a source document.
    for (const asset of picker.assets) {
      const uri = cacheLocation(asset.uri)
      if (!uri.startsWith(root) || !/^[a-z0-9_-]+\.[a-z0-9]+$/i.test(uri.slice(root.length))) continue
      try {
        const f = new File(asset.uri)
        if (cacheLocation(f.uri) === uri && f.exists) f.delete()
      } catch { /* native stage has its own copy */ }
    }
  }
}

export const transport: Bridge = {
  push: typeof native.pushStatus === 'function' && typeof native.addListener === 'function' ? native : undefined,
  async call(cmd) {
    switch (cmd.op) {
      case 'pickUploads': return { files: await chooseUploads(cmd.source) }
      case 'uploadBlock': return { data: await native.uploadBlock(String(cmd.id), Number(cmd.offset)) }
      case 'newUploadId': return { id: await native.newUploadId() }
      case 'dropUpload': await native.dropUpload(String(cmd.id)); return {}
      case 'list': return ui.load(await call(cmd))
      case 'settings':
      case 'metadata':
        await ui.save(cmd).catch(() => { throw Error('storage') })
        return {}
      case 'forget':
        await call(cmd)
        await ui.forget(String(cmd.device)).catch(() => {})
        return {}
      case 'haptic':
        await Haptics.selectionAsync()
        return {}
      case 'copy':
        if (!await Clipboard.setStringAsync(String(cmd.text), {ios:{localOnly:true}, android:{isSensitive:true}}))
          throw Error('clipboard')
        return {}
      case 'scan': return cmd.ticket ? call({op:'inspect',ticket:cmd.ticket}) : readPhoto()
      default: return call(cmd)
    }
  },
}
