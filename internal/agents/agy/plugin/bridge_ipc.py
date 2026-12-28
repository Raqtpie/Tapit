"""Private, bounded local transport for the daemon and passive observations."""
import hashlib
import json
import os
import re
import select
import shlex
import stat
import threading
import time
import unicodedata
from contextlib import contextmanager
from link_platform import LocalStreamServer, private_entry

MAX_REQUEST = 131072
REF = ("session_id", "turn_id", "call_id", "instance_id", "approval_id")
OVERLOAD = {"ok": False, "overloaded": True}


def readable(value):
    return all(unicodedata.category(c) not in ("Cc", "Cf", "Cs", "Zl", "Zp") for c in value)


def interaction_lookup(native, method, payload):
    # A failed host query is not evidence that the user dismissed a card.
    # Let the bridge report temporary unavailability, preserving the same ref.
    try:
        reply = native(method, payload)
    except (KeyError, ValueError) as exc:
        raise ConnectionError("interaction lookup failed") from exc
    if not isinstance(reply, dict):
        raise ConnectionError("interaction lookup unavailable")
    return reply


def command_text(value):
    # One literal command line only. Do not attempt to interpret shell
    # composition, substitutions or syntax hidden by control characters.
    if (not isinstance(value, str) or not readable(value)
            or len(value.encode()) > 5000 or value != value.strip()
            or re.search(r"[\x00-\x1f\x7f-\x9f\u2028-\u202e\u2066-\u2069;&|`$<>(){}\\*?~#]", value)):
        return False
    try:
        words = shlex.split(value)
    except ValueError:
        return False
    return bool(words and re.fullmatch(r"[A-Za-z0-9_./+-]+", words[0]))


class UnixServer(LocalStreamServer):
    daemon_threads = True
    block_on_close = False
    request_queue_size = 32

    def __init__(self, path, handler, workers=16):
        self.capacity = threading.BoundedSemaphore(workers)
        super().__init__(path, handler)

    def process_request(self, request, address):
        # Do not block the accept loop or queue unbounded threads.
        if not self.capacity.acquire(blocking=False):
            try:
                request.setblocking(False)
                request.sendall(json.dumps(OVERLOAD).encode()+b"\n")
            except OSError:
                pass
            self.shutdown_request(request)
            return
        try:
            super().process_request(request, address)
        except BaseException:
            self.capacity.release()
            raise

    def process_request_thread(self, request, address):
        try:
            super().process_request_thread(request, address)
        finally:
            self.capacity.release()


class Operations:
    """Serialize changes only for the same target. Never queue stale mutations."""
    def __init__(self):
        self.lock = threading.Lock()
        self.busy = set()

    @contextmanager
    def enter(self, key):
        with self.lock:
            acquired = key not in self.busy
            if acquired:
                self.busy.add(key)
        try:
            yield acquired
        finally:
            if acquired:
                with self.lock:
                    self.busy.remove(key)


def claim_path(root, key):
    return root / ("decided-" + hashlib.sha256(json.dumps(key).encode()).hexdigest())


def unique_fields(pairs):
    row = dict(pairs)
    if len(row) != len(pairs):
        raise ValueError("duplicate argument")
    return row


def binding_prefix(kind, scope, sid, turn):
    token = hashlib.sha256(json.dumps([scope.owner, sid, turn]).encode()).hexdigest()
    return kind + "-" + token + "-"


def empty_marker(st):
    return (stat.S_ISREG(st.st_mode) and st.st_nlink == 1 and st.st_size == 0
            and private_entry(st))


def retire_marker(original):
    scope, name, dev, ino = original
    marker = scope.state/name
    try:
        st = marker.lstat()
        if empty_marker(st) and (st.st_dev, st.st_ino) == (dev, ino):
            marker.unlink()
    except OSError:
        pass  # The separate, exclusive decision marker still prevents replay.


def retire_turn(kind, scope, sid, turn):
    # Only retire unclaimed prompts for an observed, completed turn.
    # Missing host responses, reconnects and sidecar restarts do not count.
    if not scope:
        return
    prefix = binding_prefix(kind, scope, sid, turn)
    for marker in scope.state.glob(prefix+"*"):
        if not re.fullmatch(r"[0-9a-f]{64}", marker.name[len(prefix):]):
            continue
        try:
            st = marker.lstat()
            retire_marker((scope, marker.name, st.st_dev, st.st_ino))
        except OSError:
            pass


class TurnHints:
    """One in-memory rendezvous. A late invocation cannot take an expired hint."""
    def __init__(self, root):
        self.lock = threading.Lock()
        self.ready = root / "steer-ready"
        self.tickets = {}

    def wait(self, peer, sid, binding, text, deadline):
        ticket = dict(binding=binding, text=text, peer=peer, event=threading.Event(),
                      deadline=deadline, started=False, receipt=None)
        with self.lock:
            if sid in self.tickets or time.monotonic() >= deadline:
                return {"not_submitted":True}
            if not self.tickets:
                # Empty signal only. Never persist or replay the user's hint.
                try:
                    self.ready.open("xb").close()
                except FileExistsError:
                    if not empty_marker(self.ready.lstat()):
                        return {"not_submitted":True}
            self.tickets[sid] = ticket
        try:
            while time.monotonic() < deadline:
                if ticket["event"].wait(min(.05, deadline-time.monotonic())):
                    break
                if select.select([peer], [], [], 0)[0]:
                    break  # The requesting client disconnected.
        finally:
            with self.lock:
                self.tickets.pop(sid, None)
                if not self.tickets:
                    self.ready.unlink(missing_ok=True)
        if ticket["receipt"]:
            return ticket["receipt"]
        if not ticket["started"]:
            return {"not_submitted":True}
        # A lost acknowledgement cannot be classified as a safe-to-retry failure.
        raise ConnectionError()

    def handoff(self, body, live, record, writer, reader):
        sid, phase = body.get("session_id"), body.get("phase")
        initial, invocation = body.get("initial"), body.get("invocation")
        if (not isinstance(sid, str) or phase not in ("PreInvocation", "PostInvocation")
                or type(initial) is not int or type(invocation) is not int or invocation < 0):
            return False
        with self.lock:
            ticket = self.tickets.get(sid)
            if not ticket or ticket["started"]:
                return False
        turn = ticket["binding"][0]
        if initial <= int(turn) or live(sid, turn) != ticket["binding"]:
            return False
        with self.lock:
            if (self.tickets.get(sid) is not ticket or ticket["started"]
                    or time.monotonic() >= ticket["deadline"]
                    or select.select([ticket["peer"]], [], [], 0)[0]):
                return False
            # Keep the origin of the hint for scoped forwarding. Tool
            # permissions are always decided by the unmodified host policy.
            record(sid, ticket["text"], turn, steering=True)
            if time.monotonic() >= ticket["deadline"]:
                return False
            ticket["started"] = True
            data = {"injectSteps":[{"userMessage":ticket["text"]}]}
            if phase == "PostInvocation":
                data["terminationBehavior"] = "force_continue"
        try:
            writer.write(json.dumps({"ok":True, "data":data}).encode()+b"\n")
            writer.flush()
            if reader.readline(16) == b"written\n":
                ticket["receipt"] = dict(steered=True, phase=phase, invocation=invocation)
        finally:
            ticket["event"].set()
        return True
