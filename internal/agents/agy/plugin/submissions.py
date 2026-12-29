"""Short-lived phone provenance, independent of the host's approval lifetime."""
import hashlib
import json
import re
import threading
import time
from bridge_ipc import unique_fields
from link_platform import private_data


# An unobserved send can outlive the 12s agentapi call and the 20s busy hint.
# Time alone may retire it only when the engine is idle.
SUBMISSION_TTL = 600


class Submissions:
    def __init__(self, root, atomic, prior_input):
        self.root, self.atomic, self.prior_input = root, atomic, prior_input
        self.lock = threading.Lock()

    def path(self, sid):
        return self.root / ("submission-" + sid)

    def record(self, sid, text, base, steering=False, structured=False):
        code = hashlib.sha256(text.strip().encode()).hexdigest()
        with self.lock:
            record = {"hash": code, "base": base, "at": time.time()}
            if structured:
                # A native slash command expands on the host. Its visible text
                # cannot be compared with the input digest in the tool hook.
                record["structured"] = True
            if steering:
                record["steering"] = True
            self.atomic(self.path(sid), record)

    def read(self, sid):
        try:
            raw = private_data(self.path(sid))
        except FileNotFoundError:
            return None
        value = json.loads(raw, object_pairs_hook=unique_fields)
        if not isinstance(value, dict) or not re.fullmatch("[0-9a-f]{64}", value.get("hash", "")):
            raise ValueError("invalid submission")
        base, at = value.get("base"), value.get("at")
        if (not isinstance(base, str) or not re.fullmatch(r"new|idle|[0-9]+", base)
                or type(at) not in (int, float) or not 0 <= at < float("inf")):
            raise ValueError("invalid submission")
        return value

    def active(self, sid, record, turn, state, answer):
        base = record["base"]
        start = -1 if base in ("new", "idle") else int(base)
        latest = -1 if turn == "idle" else int(turn)
        if latest < start:
            return True  # A lagging snapshot cannot retire a newer marker.
        if state != "running":
            if record.get("steering"):
                return False
            # The first user input can be indexed before generation starts.
            pending = latest == start or (state == "completed" and answer == -1)
            return pending and time.time() - record["at"] < SUBMISSION_TTL
        if latest <= start + 1:
            return True
        return not self.prior_input(sid, start, latest)

    def retire(self, sid, previous, turn, state, answer):
        # Only the sidecar mutates files. Hooks independently verify evidence.
        # Never unlink a replacement written while SQLite was being read.
        if not previous or self.active(sid, previous, turn, state, answer):
            return
        with self.lock:
            if self.read(sid) == previous:
                if state == "cancelled" and previous.get("base") == turn and not previous.get("steering"):
                    # Preserve only the cancelled turn number when delivery of
                    # a previous continuation was never confirmed.
                    self.atomic(self.root/("resume-"+sid), turn)
                self.path(sid).unlink(missing_ok=True)

    def continued_before(self, sid, turn):
        try:
            return json.loads(private_data(self.root/("resume-"+sid))) == turn
        except FileNotFoundError:
            return False

    def retire_continue(self, sid, turn):
        if turn == "idle":
            return
        path = self.root/("resume-"+sid)
        with self.lock:
            try:
                previous = json.loads(private_data(path))
                if int(turn) > int(previous):
                    path.unlink(missing_ok=True)
            except FileNotFoundError:
                pass
