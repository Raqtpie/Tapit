#!/bin/bash
# Build one ARM64 release. Supply Gradle flags after "npm run release:android --".
set -euo pipefail
cd "$(dirname "$0")/.."
for arg in "$@"; do
  if [[ "$arg" == --offline ]]; then export EXPO_OFFLINE=1; fi
done

if [[ -z "${TAPIT_GOOGLE_SERVICES_JSON:-}" && -f android/app/google-services.json ]]; then
  echo "Existing Google Services configuration detected. Use a fresh checkout or supply TAPIT_GOOGLE_SERVICES_JSON." >&2
  exit 1
fi
export NODE_ENV=production
node node_modules/expo/bin/cli prebuild --platform android --no-install --no-clean \
    --template "$PWD/node_modules/expo/template.tgz"
cd android
./gradlew :app:assembleRelease -PreactNativeArchitectures=arm64-v8a "$@"
