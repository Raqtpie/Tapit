r"""Check generated Expo projects offline, without loading signing inputs.

In mobile/app, generate both projects with the installed Expo template.

EXPO_OFFLINE=1 node node_modules/expo/bin/cli prebuild --no-install --no-clean \
    --template "$PWD/node_modules/expo/template.tgz"

Then run python3 tool/check-native-config.py [--platform android|ios].
Verify the signature of a built artifact separately.
"""
import argparse
import json
import os
import plistlib
import re
from pathlib import Path
from xml.etree import ElementTree


APP = Path(__file__).resolve().parents[1]


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def check_android(expo):
    android = APP / 'android'
    config = expo['android']
    build = (android / 'app/build.gradle').read_text(encoding='utf-8')
    build = re.sub(r'/\*.*?\*/|^[ \t]*//[^\n]*', '', build, flags=re.DOTALL | re.MULTILINE)
    for key, value in (('applicationId', config['package']), ('versionCode', str(config['versionCode'])),
                       ('versionName', expo['version'])):
        values = re.findall(rf"""(?m)^\s*{key}\s+['"]?([^'"\s]+)['"]?$""", build)
        require(values == [value], f'Android {key} does not match app.json')

    # The Expo template signs release with the debug key unless our plugin ran.
    hook = "apply from: new File(projectRoot, 'tool/android-release.gradle')"
    require(build.splitlines().count(hook) == 1 and (APP / 'tool/android-release.gradle').is_file(),
            'Missing or duplicated Tapit release signing hook')
    without_debug, debug_count = re.subn(r'\bdebug\s*\{\s*signingConfig signingConfigs\.debug\s*}', '', build)
    require(debug_count == 1 and not re.search(r'\bsigningConfig\b', without_debug),
            'Unexpected signing configuration outside the Android debug build')
    release = re.findall(r'\brelease\s*\{([^{}]*)}', build)
    require(len(release) == 1 and 'shrinkResources enableShrinkResources.toBoolean()' in release[0]
            and 'minifyEnabled enableMinifyInReleaseBuilds' in release[0],
            'Android release must use resource shrinking and R8')
    require("enableBundleCompression = (findProperty('android.enableBundleCompression')" in build,
            'Android bundle compression property is disconnected')
    props = (android / 'gradle.properties').read_text(encoding='utf-8')
    for key in ('android.enableMinifyInReleaseBuilds', 'android.enableShrinkResourcesInReleaseBuilds',
                'android.enableBundleCompression'):
        values = re.findall(rf'(?m)^[ \t]*{re.escape(key)}[ \t]*[=: \t][ \t]*(.*)$', props)
        require(values == ['true'] and f"findProperty('{key}')" in build,
                f'Expected {key}=true and its Gradle binding')

    main = android / 'app/src/main'
    manifest = ElementTree.parse(main / 'AndroidManifest.xml')
    app = manifest.find('application')
    ns = '{http://schemas.android.com/apk/res/android}'
    channel = os.environ.get('TAPIT_ANDROID_CHANNEL', 'github')
    require(channel in ('github', 'play'), 'Unknown Android distribution channel')
    installer = [p.get('{http://schemas.android.com/tools}node') for p in manifest.findall('uses-permission')
                 if p.get(ns + 'name') == 'android.permission.REQUEST_INSTALL_PACKAGES']
    require(installer == (['remove'] if channel == 'play' else [None]), 'Incorrect installer permission for ' + channel)
    require(config['allowBackup'] is False and app is not None and app.get(ns + 'allowBackup') == 'false'
            and app.get(ns + 'fullBackupContent') == 'false'
            and app.get(ns + 'dataExtractionRules') == '@xml/tapit_extraction_rules'
            and (main / 'res/xml/tapit_extraction_rules.xml').is_file(),
            'Missing Tapit Android backup exclusions')
    print('Android release hook, shrinking, compression, app identity and backup settings checked')


def check_ios(expo):
    ios = APP / 'ios'
    name, config = expo['name'], expo['ios']
    info = plistlib.loads((ios / name / 'Info.plist').read_bytes())
    project = (ios / f'{name}.xcodeproj/project.pbxproj').read_text(encoding='utf-8')
    identifiers = re.findall(r'(?m)^\s*PRODUCT_BUNDLE_IDENTIFIER = "?([^";]+)"?;', project)
    require(identifiers == [config['bundleIdentifier']] * 2
            and info.get('CFBundleIdentifier') == '$(PRODUCT_BUNDLE_IDENTIFIER)',
            'Check iOS Debug and Release bundle identifiers against app.json')
    plists = re.findall(r'(?m)^\s*INFOPLIST_FILE = "?([^";]+)"?;', project)
    require(plists == [f'{name}/Info.plist'] * 2, 'Unexpected Xcode Info.plist location')
    require(info.get('CFBundleVersion') == config['buildNumber']
            and info.get('CFBundleShortVersionString') == expo['version'],
            'iOS build number or version does not match app.json')
    require(config.get('userInterfaceStyle', expo.get('userInterfaceStyle')) == 'automatic'
            and info.get('UIUserInterfaceStyle', 'Automatic') == 'Automatic',
            'iOS must follow system appearance. Regenerate Info.plist from app.json.')
    for key, expected in config.get('infoPlist', {}).items():
        require(info.get(key) == expected, f'iOS {key} does not match app.json')
    print('iOS bundle identity, version, system appearance and Info.plist checked')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--platform', choices=('android', 'ios'))
    platform = parser.parse_args().platform
    expo = json.loads((APP / 'app.json').read_text(encoding='utf-8'))['expo']
    try:
        if platform != 'ios':
            check_android(expo)
        if platform != 'android':
            check_ios(expo)
    except FileNotFoundError as error:
        raise SystemExit(f'Missing {Path(error.filename).relative_to(APP)}. Run Expo prebuild first.')
