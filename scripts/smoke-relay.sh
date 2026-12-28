#!/bin/sh
# A loopback-only disposable Compose stack. No real Tapit profile or Agent.
set -eu
umask 077
cd "$(dirname "$0")/.."
root=$(mktemp -d "${TMPDIR:-/tmp}/tapit-relay.XXXXXXXX")
name=tapit-check-$(basename "$root" | tr '[:upper:]' '[:lower:]' | tr -cd 'a-z0-9')
export TAPIT_HOME="$root/host" TAPIT_RELAY_IMAGE="tapit-relay:$name"
export TAPIT_RELAY_PORT=0
compose() { docker compose --env-file /dev/null -f deploy/compose.yaml -p "$name" "$@"; }
cleanup() {
 if [ -n "${TAPIT_RELAY_HOST:-}" ] && [ -f "$root/started" ]; then
  compose down --timeout 5 >/dev/null
  docker image rm "$TAPIT_RELAY_IMAGE" >/dev/null 2>&1 || true
 fi
 case "$root" in */tapit-relay.????????) rm -rf -- "$root";; esac
}
trap cleanup EXIT
trap 'exit 1' TERM INT
# The relay key is scoped to the final host port. Let Docker allocate an
# ephemeral port, then pin that same port during the restricted deployment.
go build -mod=readonly -trimpath -o "$root/tapit" ./cmd/tapit
"$root/tapit" init >/dev/null
export TAPIT_RELAY_HOST=$("$root/tapit" relay-key --relay 127.0.0.1:7788)
touch "$root/started"
compose up -d --build --wait --wait-timeout 60
addr=$(compose port relay 7788)
case "$addr" in 127.0.0.1:*) ;; *) echo 'Expected loopback publishing' >&2;exit 1;; esac
TAPIT_RELAY_PORT=${addr##*:}
TAPIT_RELAY_HOST=$("$root/tapit" relay-key --relay "$addr")
compose up -d --no-build --pull never --wait --wait-timeout 60
"$root/tapit" doctor --relay "$addr"
"$root/tapit" --home "$root/not-listed" init --relay "$addr" >/dev/null
"$root/tapit" --home "$root/not-listed" relay-key >/dev/null
if "$root/tapit" --home "$root/not-listed" pair --ttl 3s --qr-file "$root/not-issued.png" >"$root/rejection" 2>&1;then
 echo 'Unexpected admission' >&2
 exit 1
fi
grep -q 'relay did not admit' "$root/rejection"
test ! -e "$root/not-issued.png"
compose up --no-build --pull never --force-recreate -d --wait --wait-timeout 60
"$root/tapit" doctor --relay "$addr"
echo 'Tapit relay smoke test passed'
