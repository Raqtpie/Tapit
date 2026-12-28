const { IOSConfig, withDangerousMod, withEntitlementsPlist, withInfoPlist } = require('expo/config-plugins')
const { readFile, writeFile } = require('node:fs/promises')
const path = require('node:path')

// Expo's scene delegate forwards links and shortcuts, but not notificationResponse.
// Capture only the user's tap before React Native starts. Leave Expo's setup intact.
const tapImport = 'internal import UIKit\ninternal import UserNotifications\ninternal import TapitCore\n'
const tapHandler = `
  override func scene(
    _ scene: UIScene,
    willConnectTo session: UISceneSession,
    options connectionOptions: UIScene.ConnectionOptions
  ) {
    if let response = connectionOptions.notificationResponse {
      TapitPushSubscriber.handle(response)
    }
    super.scene(scene, willConnectTo: session, options: connectionOptions)
  }
`

module.exports = config => {
  const environment = process.env.TAPIT_APNS_ENVIRONMENT
  if (environment && environment !== 'development' && environment !== 'production') {
    throw new Error('TAPIT_APNS_ENVIRONMENT must be development, production, or unset')
  }
  withEntitlementsPlist(config, c => {
    if (environment) c.modResults['aps-environment'] = environment
    else delete c.modResults['aps-environment']
    return c
  })
  withInfoPlist(config, c => {
    if (environment) c.modResults.TapitAPNsEnabled = true
    else delete c.modResults.TapitAPNsEnabled
    return c
  })
  return withDangerousMod(config, ['ios', async c => {
    const file = path.join(IOSConfig.Paths.getSourceRoot(c.modRequest.projectRoot), 'SceneDelegate.swift')
    const original = await readFile(file, 'utf8').catch(error => {
      if (!environment && error.code === 'ENOENT') return ''
      throw error
    })
    let source = original
    if (environment && !source.includes(tapHandler)) {
      const anchor = /class SceneDelegate\s*:\s*ExpoAppSceneDelegate\s*\{/
      if (!anchor.test(source) || /\bfunc\s+scene\s*\(/.test(source)) {
        throw new Error('Check notification routing in the new Expo scene delegate')
      }
      source = tapImport + source.replace(anchor, match => match + tapHandler)
    } else if (!environment && source.includes(tapHandler)) {
      source = source.replace(tapImport, '').replace(tapHandler, '')
    }
    if (source !== original) await writeFile(file, source)
    return c
  }])
}
