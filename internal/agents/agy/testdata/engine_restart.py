"""Real sidecar processes, synthetic parent and local socket. No AGY or account."""
import json
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import time


def version_at(sock):
    try:
        with socket.socket(socket.AF_UNIX) as peer:
            peer.settimeout(.5)
            peer.connect(str(sock))
            peer.sendall(b'{"op":"capabilities","body":{}}\n')
            with peer.makefile("rb") as response:
                line = response.readline()
            if line:
                return json.loads(line).get("data", {}).get("version")
    except OSError:
        return None


def wait_version(sock, version):
    deadline = time.monotonic() + 5
    while time.monotonic() < deadline:
        if version_at(sock) == version:
            return
        time.sleep(.025)
    raise AssertionError("Link did not take ownership: " + version)


with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp).resolve()
    plugin = Path(__file__).resolve().parents[1] / "plugin"
    for file in plugin.glob("*.py"):
        if file.name != "worker.py":
            shutil.copyfile(file, root / file.name)
    (root / "agentapi").symlink_to(sys.executable)  # capabilities never invokes this
    (root / "scope.json").write_text("{}")
    (root / "scope.json").chmod(0o600)
    enabled = root / "enabled"
    enabled.write_text("projects")
    sock = root / "bridge.sock"
    for name in ("first", "second"):
        source = (plugin / "worker.py").read_text().replace("@@VERSION@@", name)
        for key, value in dict(ROOT=str(root), SESSION="projects", WRITE_ROOT="", NATIVE_STOP=False).items():
            source = source.replace("@@" + key + "@@", repr(value))
        (root / (name + ".py")).write_text(source)

    options = dict(cwd=root, env={"HOME": str(root), "PATH": str(root)})
    # The engine can die without terminating its child. Keep the original
    # parent alive until a second sidecar has begun competing for the lock.
    launcher = ("import sys, subprocess; "
                "subprocess.Popen([sys.executable, '-IB', 'first.py'], stdin=subprocess.DEVNULL); "
                "sys.stdin.read()")
    parent = subprocess.Popen([sys.executable, "-IB", "-c", launcher], stdin=subprocess.PIPE, **options)
    replacement = None
    try:
        wait_version(sock, "first")
        replacement = subprocess.Popen([sys.executable, "-IB", "second.py"], **options)
        time.sleep(.25)
        assert replacement.poll() is None and version_at(sock) == "first"
        parent.stdin.close()
        assert parent.wait(3) == 0
        wait_version(sock, "second")
        assert enabled.read_text() == "projects"
        enabled.unlink()
        assert replacement.wait(3) == 0 and not sock.exists()
    finally:
        enabled.unlink(missing_ok=True)
        parent.stdin.close()
        for child in (parent, replacement):
            if child and child.poll() is None:
                child.terminate()
                child.wait(3)
    print("PASS Link releases an orphaned socket and hands off to a replacement engine")
