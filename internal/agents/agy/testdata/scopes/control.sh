#!/bin/sh
set -eu
umask 077
root=$(CDPATH='' cd "$(dirname "$0")" && pwd -P)
test -S "$root/fixture.sock"
if test "$#" -eq 1 && test "$1" = pair; then
 exec /usr/bin/env -i HOME="$root/lab" TMPDIR="$root/lab" PATH="/usr/bin:/bin" \
   "$root/tools/tapit" --home "$root/lab/tapit" pair --ttl 5m --relay 127.0.0.1:57952 --qr-file "$root/phone.png" >/dev/null
fi
exec /usr/bin/env -i HOME="$root/lab" TMPDIR="$root/lab" PATH="/usr/bin:/bin" /usr/bin/python3 -IB - "$root/fixture.sock" "$@" <<'PY'
import sys,socket,json
with socket.socket(socket.AF_UNIX) as s:
    s.settimeout(20)
    s.connect(sys.argv[1])
    s.sendall((" ".join(sys.argv[2:])+"\n").encode())
    out=json.loads(s.makefile("rb").readline())
    print(json.dumps(out,ensure_ascii=False))
    if out.get("error"):raise SystemExit(1)
PY
