"""Local filesystem, process and private transport operations for Tapit Link.

The current installer targets macOS. A backend must implement equivalent
owner checks before it can accept requests on another platform.
"""
from contextlib import contextmanager
import os
import socket
import socketserver
import stat
import time


def owned_by_user(st):
    return hasattr(os, "getuid") and st.st_uid == os.getuid()


def private_entry(st):
    return owned_by_user(st) and not st.st_mode & 0o077


def private_data(path, limit=1024):
    st = path.lstat()
    if (not stat.S_ISREG(st.st_mode) or st.st_nlink != 1
            or not private_entry(st) or st.st_size > limit):
        raise ValueError()
    with open_snapshot(path) as src:
        if not os.path.samestat(st, os.fstat(src.fileno())):
            raise ValueError()
        data = src.read(limit + 1)
    if len(data) != st.st_size:
        raise ValueError()
    return data


def open_snapshot(path):
    return os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb")


class LocalStreamServer(getattr(socketserver, "ThreadingUnixStreamServer", object)):
    def __init__(self, path, handler):
        if not hasattr(socketserver, "ThreadingUnixStreamServer"):
            raise OSError("private local transport unsupported")
        super().__init__(str(path), handler)
        os.chmod(path, 0o600)


@contextmanager
def connect_local(path, timeout):
    before = path.lstat()
    if not stat.S_ISSOCK(before.st_mode) or not private_entry(before):
        raise PermissionError()
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as peer:
        peer.settimeout(timeout)
        peer.connect(str(path))
        after = path.lstat()
        if not os.path.samestat(before, after) or not private_entry(after):
            raise PermissionError()
        yield peer


@contextmanager
def own_endpoint(root, path, active):
    """Only the lock holder may remove a socket, even during a handoff."""
    import fcntl
    with (root/"owner.lock").open("a") as lock:
        # A replacement can start before the previous accept loop wakes.
        deadline = time.monotonic() + 2
        while active():
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except BlockingIOError:
                if time.monotonic() >= deadline:
                    raise
                time.sleep(.05)
        if not active():
            yield False
            return
        if os.path.lexists(path):
            if not stat.S_ISSOCK(path.lstat().st_mode):
                yield False
                return
            path.unlink()
        yield True


def engine_parent():
    # Capture the parent before importing the rest of the sidecar. An orphan
    # can still read SQLite, but cannot service the original engine's requests.
    return os.getppid()


def private_state(root, parent):
    return (parent > 1 and engine_parent() == parent and root.resolve() == root
            and private_entry(root.stat()) and (root / "enabled").is_file())


@contextmanager
def serve_endpoint(root, path, active, server_class, handler):
    """Keep the lock through cleanup. Do not unlink a replacement endpoint."""
    with own_endpoint(root, path, active) as acquired:
        if not acquired:
            yield None
            return
        with server_class(path, handler) as server:
            identity = path.lstat()
            server.timeout = .5
            try:
                yield server
            finally:
                if os.path.lexists(path) and os.path.samestat(identity, path.lstat()):
                    path.unlink()
