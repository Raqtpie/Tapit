const {
  AndroidConfig, withAndroidManifest, withGradleProperties, withAppBuildGradle, withProjectBuildGradle, withDangerousMod,
} = require('expo/config-plugins')

// Keep these settings reproducible after a clean Expo prebuild.
const properties = {
  'expo.gif.enabled': 'false',
  'expo.webp.enabled': 'false',
  'expo.webp.animated': 'false',
  'android.enableMinifyInReleaseBuilds': 'true',
  'android.enableShrinkResourcesInReleaseBuilds': 'true',
  'android.enableBundleCompression': 'true',
}
const release = "apply from: new File(projectRoot, 'tool/android-release.gradle')"

function withMessaging(config) {
  return withAndroidManifest(config, c => {
    const app = AndroidConfig.Manifest.getMainApplicationOrThrow(c.modResults)
    // Do not create an FCM token before the user explicitly opts in.
    for (const key of ['firebase_messaging_auto_init_enabled', 'firebase_analytics_collection_enabled',
      'firebase_messaging_notification_delegation_enabled']) {
      AndroidConfig.Manifest.addMetaDataItemToMainApplication(app, key, 'false')
    }
    const service = 'dev.tapit.core.TapitMessagingService'
    const activity = 'dev.tapit.core.PushRouteActivity'
    app.service = (app.service || []).filter(entry => entry.$['android:name'] !== service)
    app.service.push({
      $: { 'android:name': service, 'android:exported': 'false' },
      'intent-filter': [{ action: [{ $: { 'android:name': 'com.google.firebase.MESSAGING_EVENT' } }] }],
    })
    app.activity = app.activity.filter(entry => entry.$['android:name'] !== activity)
    app.activity.push({ $: {
      'android:name': activity, 'android:exported': 'false', 'android:noHistory': 'true',
      'android:excludeFromRecents': 'true', 'android:taskAffinity': '',
      'android:theme': '@android:style/Theme.NoDisplay',
    } })
    return c
  })
}

// Put this permission on the application, never on the reusable library.
// Repeated prebuilds must also remove a previous direct-download declaration.
function withInstaller(config) {
  const channel = process.env.TAPIT_ANDROID_CHANNEL ?? 'github'
  if (!['github', 'play'].includes(channel)) throw new Error('Expected TAPIT_ANDROID_CHANNEL=github or play')
  return withAndroidManifest(config, c => {
    const manifest = c.modResults.manifest
    const permission = 'android.permission.REQUEST_INSTALL_PACKAGES'
    const rows = (manifest['uses-permission'] || []).filter(row => row.$['android:name'] !== permission)
    const attributes = { 'android:name': permission }
    if (channel === 'play') {
      manifest.$['xmlns:tools'] = 'http://schemas.android.com/tools'
      attributes['tools:node'] = 'remove'
    }
    manifest['uses-permission'] = [...rows, { $: attributes }]
    return c
  })
}

module.exports = config => {
  withInstaller(config)
  // Keep the external path out of the public Expo config bundled into JS.
  const file = process.env.TAPIT_GOOGLE_SERVICES_JSON
  if (file) {
    withMessaging(config)
    const services = { android: { googleServicesFile: file } }
    const google = AndroidConfig.GoogleServices
    withProjectBuildGradle(config, c => {
      c.modResults.contents = google.setClassPath(services, c.modResults.contents)
      return c
    })
    withAppBuildGradle(config, c => {
      c.modResults.contents = google.applyPlugin(services, c.modResults.contents)
      return c
    })
    withDangerousMod(config, ['android', async c => {
      await google.setGoogleServicesFile(services, c.modRequest.projectRoot)
      return c
    }])
  }
  withGradleProperties(config, c => {
    const rows = c.modResults.filter(r => r.type !== 'property' || r.key !== 'expo.camera.barcode-scanner-enabled')
    c.modResults = rows
    for (const [key, value] of Object.entries({ ...properties, 'tapit.fcm.enabled': String(!!file) })) {
      const row = rows.find(r => r.type === 'property' && r.key === key)
      if (row) row.value = value
      else rows.push({ type: 'property', key, value })
    }
    return c
  })
  return withAppBuildGradle(config, c => {
    const file = c.modResults
    if (file.language !== 'groovy') throw new Error('Tapit requires the Expo Groovy Android template')
    // Leave debug unchanged. Never fall back to a development key in release.
    const debugFallback = /(\brelease\s*\{\s*)(?:\/\/[^\n]*\n\s*)*signingConfig signingConfigs\.debug\s*\n/
    if (!file.contents.includes(release)) {
      if (!debugFallback.test(file.contents)) throw new Error('Check release signing in the new Expo template')
      file.contents = file.contents.replace(debugFallback, 'release {\n').trimEnd() + '\n\n' + release + '\n'
    }
    return c
  })
}
