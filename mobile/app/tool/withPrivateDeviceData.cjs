const { withAndroidManifest, withDangerousMod } = require('expo/config-plugins')
const { mkdir, writeFile } = require('node:fs/promises')
const path = require('node:path')

// Neither an Android cloud restore nor an OEM device transfer can restore
// the per-install Keystore keys. Keep encrypted records and local history together.
const exclusions = ['root','file','database','sharedpref','external','device_root','device_file','device_database','device_sharedpref']
  .map(domain => '    <exclude domain="' + domain + '" path="."/>').join('\n')
module.exports = config => {
  withAndroidManifest(config, c => {
    const attributes = c.modResults.manifest.application[0].$
    attributes['android:allowBackup'] = 'false'
    attributes['android:fullBackupContent'] = 'false'
    attributes['android:dataExtractionRules'] = '@xml/tapit_extraction_rules'
    return c
  })
  return withDangerousMod(config, ['android', async c => {
    const dir = path.join(c.modRequest.platformProjectRoot, 'app/src/main/res/xml')
    await mkdir(dir, {recursive:true})
    await writeFile(path.join(dir, 'tapit_extraction_rules.xml'),
      '<data-extraction-rules>\n  <cloud-backup>\n'+exclusions+'\n  </cloud-backup>\n  <device-transfer>\n'+exclusions+'\n  </device-transfer>\n</data-extraction-rules>\n')
    return c
  }])
}
