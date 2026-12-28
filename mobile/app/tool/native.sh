#!/bin/bash
# Run from the app directory at build time. Build artifacts are generated locally.
set -eu
cd "$(dirname "$0")/.."
case "$1" in
 android)
   ndk="$2"
   case "$(uname -s)" in
    Darwin) host=darwin-x86_64 ;;
    Linux) host=linux-x86_64 ;;
    *) echo "Use macOS or Linux for Android builds" >&2; exit 2 ;;
   esac
   for abi in ${TAPIT_ABIS:-arm64-v8a armeabi-v7a x86_64}; do
    android=android
    case "$abi" in
      arm64-v8a) arch=arm64; triple=aarch64 ;;
      armeabi-v7a) arch=arm; triple=armv7a; android=androideabi ;;
      x86) arch=386; triple=i686 ;;
      x86_64) arch=amd64; triple=x86_64 ;;
      *) exit 2 ;;
    esac
    target="$TAPIT_OUT/$abi"
    mkdir -p "$target"
    CGO_ENABLED=1 GOOS=android GOARCH="$arch" CC="$ndk/toolchains/llvm/prebuilt/$host/bin/$triple-linux-${android}24-clang" \
       go build -trimpath -buildmode=c-shared -ldflags="-s -w -extldflags=-Wl,-z,max-page-size=16384" -o "$target/libtapit.so" ./native
    rm -f "$target/libtapit.h"
   done
   ;;
 ios)
   # Xcode invokes this phase for both simulator and device.
   sdk="${PLATFORM_NAME:?}"
   sysroot="$(xcrun --sdk "$sdk" --show-sdk-path)"
   out="$BUILT_PRODUCTS_DIR"
   mkdir -p "$out"
   parts=()
   for cpu in $ARCHS; do
      case "$cpu" in
        arm64) arch=arm64 ;;
        x86_64) arch=amd64 ;;
        *) exit 2 ;;
      esac
      suffix=""
      if [[ $sdk == iphonesimulator ]]; then suffix="-simulator"; fi
      flags="-isysroot $sysroot -target $cpu-apple-ios${IPHONEOS_DEPLOYMENT_TARGET}${suffix}"
      CGO_ENABLED=1 GOOS=ios GOARCH="$arch" CC="$(xcrun --sdk "$sdk" --find clang)" \
        CGO_CFLAGS="$flags" CGO_LDFLAGS="$flags" \
        go build -trimpath -buildmode=c-archive -o "$out/libtapit-$cpu.a" ./native
      parts+=("$out/libtapit-$cpu.a")
   done
   xcrun lipo -create "${parts[@]}" -output "$out/libtapit.a"
   ;;
 *) echo "Expected android or ios" >&2; exit 2 ;;
esac
