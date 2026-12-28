#!/bin/sh
# Build target runs this after 'make build' for the current Unix host.
set -eu
cd "$(dirname "$0")/.."
umask 077
version=$(./bin/tapit --version | awk '$1=="tapit" && $2=="version" { print $3 }')
case "$version" in ''|*[!a-zA-Z0-9.+-]*) echo 'Invalid version' >&2;exit 1;; esac
go_bin=${GO:-go}
os=$("$go_bin" env GOOS)
arch=$("$go_bin" env GOARCH)
case "$os" in darwin|linux) ;; *) echo 'Use macOS or Linux to package the native CLI' >&2;exit 1;; esac
name="tapit-$version-$os-$arch"
mkdir -p dist
work=$(mktemp -d ./dist/.tapit-pack.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
trap 'exit 1' INT TERM
mkdir "$work/$name"
install -m 0755 bin/tapit "$work/$name/tapit"
install -m 0644 LICENSE "$work/$name/LICENSE"
# Keep both guides readable inside the standalone CLI archive. Links to
# the rest of the source tree point to the published repository.
package_guide() {
 source_root='https://github.com/Raqtpie/Tapit/blob/main'
 sed -e "s|](\.\./|]($source_root/|g" \
     -e "s|](pairing\.md)|]($source_root/docs/pairing.md)|g" \
     -e "s|](push-delivery\.md)|]($source_root/docs/push-delivery.md)|g" \
     -e 's|](installation\.md)|](README.zh-CN.md)|g' \
     -e 's|](getting-started\.md)|](README.md)|g' "$1" >"$work/$name/$2"
 chmod 0644 "$work/$name/$2"
}
package_guide docs/getting-started.md README.md
package_guide docs/installation.md README.zh-CN.md
hash_file(){
 if command -v shasum >/dev/null 2>&1;then shasum -a 256 "$@";else sha256sum "$@";fi
}
(
 cd "$work/$name"
 hash_file tapit README.md README.zh-CN.md LICENSE >SHA256SUMS
)
(
 cd "$work"
 COPYFILE_DISABLE=1 tar -czf "$name.tar.gz" "$name"
 hash_file "$name.tar.gz" >"$name.tar.gz.sha256"
)
mv "$work/$name.tar.gz" "$work/$name.tar.gz.sha256" dist/
printf 'dist/%s.tar.gz\n' "$name"
