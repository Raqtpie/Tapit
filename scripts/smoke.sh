#!/bin/sh
# Smoke-test the built macOS/Linux binaries. Uses an isolated Tapit data directory.
set -eu
cd "$(dirname "$0")/.."
umask 077
root=$(mktemp -d "${TMPDIR:-/tmp}/tapit-smoke.XXXXXXXX")
export TAPIT_HOME="$root/data"
relay_pid=
daemon_pid=
cleanup(){
 for pid in "$daemon_pid" "$relay_pid"; do
  if test -n "$pid"; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
 done
 for f in "$root/relay.log" "$root/daemon.log" "$root/local" "$TAPIT_HOME/config.yaml" "$TAPIT_HOME/identity.pem" "$TAPIT_HOME/tapit.db" "$TAPIT_HOME/tapit.db-wal" "$TAPIT_HOME/tapit.db-shm" "$TAPIT_HOME/tapit.db-journal"; do
  if test -f "$f"; then unlink "$f"; fi
 done
 if test -d "$TAPIT_HOME"; then rmdir "$TAPIT_HOME"; fi
 rmdir "$root"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
wait_for_listen(){
 for i in $(seq 1 100); do
  if grep -q 'listening on' "$1"; then
   awk '/listening on/{print $4;exit}' "$1"
   return
  fi
  sleep 0.1
 done
 cat "$1" >&2
 exit 1
}

bin/tapit init
printf 'storage:\n  driver: sqlite\n  sqlite:\n    path: tapit.db\ndaemon:\n  listen: 127.0.0.1:0\n' > "$TAPIT_HOME/config.yaml"
bin/tapit init
bin/tapit-server --listen 127.0.0.1:0 > "$root/relay.log" 2>&1 &
relay_pid=$!
bin/tapit daemon > "$root/daemon.log" 2>&1 &
daemon_pid=$!
addr=$(wait_for_listen "$root/relay.log")
local_addr=$(wait_for_listen "$root/daemon.log")
# Point the separate CLI process at the ephemeral daemon port.
sed "s/127.0.0.1:0/$local_addr/" "$TAPIT_HOME/config.yaml" > "$root/local"
mv "$root/local" "$TAPIT_HOME/config.yaml"
bin/tapit --json status | grep '"daemon_reachable":true'
bin/tapit doctor --relay "$addr"
bin/tapit --json devices | grep -xF '[]'
bin/tapit scan
echo "Tapit smoke test passed"
