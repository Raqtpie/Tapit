"""Conversation presets for the Antigravity App. Never write a global or project preference."""
from collections import OrderedDict
import threading
import time
import uuid

from agy_wire import field

# The desktop AgentPermissionPreset enum differs from the CLI and cloud APIs.
# In App 2.43.1 choosing Request Review explicitly writes DEFAULT (1), even
# when the inherited preset is Turbo. Only an absent/zero override inherits.
MODES = {1: "review", 2: "review", 6: "auto", 3: "turbo"}
PREFIX = "AGENT_PERMISSION_PRESET_"
NAMES = {
    PREFIX + "REQUEST_REVIEW": "review",
    PREFIX + "DEFAULT": "review",
    PREFIX + "AUTO": "auto",
    PREFIX + "TURBO": "turbo",
}
CHANGES = {"review": PREFIX + "DEFAULT", "auto": PREFIX + "AUTO", "turbo": PREFIX + "TURBO"}


def archived(raw):
    if not raw:
        return False
    try:
        return bool(field(field(raw, 15, 2) or b"", 4, 0))
    except ValueError:
        # A damaged annotation cannot grant a mutation. Keep a read-only row.
        return False


def idle_root(raw, sid, project, count, outside):
    """Validate the Desktop summary independently of the flattened SQL columns."""
    if not raw or len(raw) > 2**20 or type(count) is not int or count < 0:
        raise ValueError()
    trajectory = (field(raw, 4, 2) or b"").decode("ascii")
    # Only local Jetbox roots. Reject pending interactions, active children,
    # non-idle, killed, cloud, background process, subagent and remote caches.
    if (str(uuid.UUID(trajectory)) != trajectory or field(raw, 8, 2) is not None
            or field(raw, 5, 0) not in (None, 1) or field(raw, 20, 0) not in (None, 0, 18)
            or field(raw, 2, 0) not in (None, count)
            or any(field(raw, k, 0) for k in (18, 21, 23, 27, 29, 30, 32, 33))):
        raise ValueError()
    meta = field(raw, 17, 2) or b""
    if (field(meta, 5, 2) or field(meta, 6, 2) not in (None, sid.encode())
            or field(meta, 17, 0) or field(meta, 23, 2) is not None
            or field(meta, 8, 2) is not None):
        raise ValueError()
    ann = field(raw, 15, 2) or b""
    if field(ann, 4, 0):
        raise ValueError()
    pid = field(meta, 18, 2)
    if pid is not None and pid not in ((b"", outside.encode()) if project == "@general" else (project.encode(),)):
        raise ValueError()
    tag = field(ann, 19, 0)
    if tag and tag not in MODES:
        raise ValueError()
    return trajectory, MODES.get(tag)


def initial_preset(native, sid, mode, check):
    # Never rely on an inherited match. A change in the project default
    # between allocation and submission must not change this explicit choice.
    if check() == mode:
        return
    result = native("UpdateConversationAnnotations", {
        "cascadeId": sid, "mergeAnnotations": True,
        "annotations": {"permissionPreset": CHANGES[mode]},
    })
    if result != {}:
        raise ValueError()
    deadline = time.monotonic() + 2.5
    while check() != mode:
        if time.monotonic() >= deadline:
            raise ValueError()
        time.sleep(.08)


def inherited(native, project):
    # Desktop 2.43.1 can store its own Outside of Project placeholder on
    # a manually opened chat. It inherits the global preset, like an empty ID.
    if project and project != "outside-of-project":
        if str(uuid.UUID(project)) != project:
            raise ValueError()
        answer = native("ReadProjects", {"ids": [project]})
        item, = answer["projects"]
        if item.get("id") != project or item.get("archived") or answer.get("failedIds"):
            raise ValueError()
        name = item.get("settings", {}).get("permissionPreset")
        if name not in (None, PREFIX + "UNSPECIFIED"):
            return "project", NAMES[name]
    # Never forward the settings object (it can also contain local grants).
    return "global", NAMES[native("GetPermissionSettings", {})["globalPreset"]]


class Presets:
    def __init__(self, field):
        self.field = field
        self.versions = OrderedDict()
        self.lock = threading.Lock()

    def inspect(self, sid, lookup, native, enabled, idle, include_origin):
        project, state, steps, busy, modified, raw = row = lookup()
        if not raw or len(raw) > 2**20:
            raise ValueError()
        # CascadeTrajectorySummary.annotations (15), ConversationAnnotations.permission_preset (19).
        # Duplicate or wrong-wire fields must not silently fall back to a broader default.
        trajectory = self.field(raw, 4, 2)
        if not trajectory or str(uuid.UUID(trajectory.decode("ascii"))).encode() != trajectory:
            raise ValueError()
        annotations = self.field(raw, 15, 2) or b""
        if self.field(annotations, 4, 0):  # archived
            raise ValueError()
        tag = self.field(annotations, 19, 0)
        default = None
        if tag in (None, 0):
            source, mode = inherited(native, project)
            default = mode
        else:
            source, mode = "conversation", MODES[tag]
            if include_origin:
                _, default = inherited(native, project)
        if default and lookup() != row:
            raise ValueError()
        choices = enabled()
        changeable = (state == "CASCADE_RUN_STATUS_IDLE" and not busy
                      and self.field(raw, 8, 2) is None and idle(sid))
        key = (trajectory, project, steps, modified, state, bool(busy), source, tag, mode, choices, changeable)
        with self.lock:
            prev = self.versions.get(sid)
            if not prev or prev[0] != key:
                self.versions[sid] = (key, str(uuid.uuid4()))
            self.versions.move_to_end(sid)
            if len(self.versions) > 256:
                self.versions.popitem(last=False)
            revision = self.versions[sid][1]
        value = dict(session_id=sid, revision=revision, mode=mode,
                     choices=list(choices) if changeable else [])
        if include_origin:
            value.update(origin=source, default_mode=default)
        return value, source

    def handle(self, op, body, lookup, native, enabled, idle):
        sid = body["session_id"]
        try:
            include_origin = body.get("include_origin") is True
            def view():
                return self.inspect(sid, lookup, native, enabled, idle, include_origin)
            if op == "permission.read":
                return view()[0]
            mode = body.get("mode")
            if op != "permission.set" or mode not in CHANGES or not enabled():
                return None
            old, _ = view()
            if (old["revision"] != body.get("revision") or mode == old["mode"]
                    or mode not in old["choices"]):
                return None
            reset = body.get("reset_to_default") is True
            if reset and (not include_origin or old.get("default_mode") != mode or old["origin"] != "conversation"):
                return None
            # The host has no conditional write. Consume this revision before the
            # single attempt, and only merge the preset of the validated root.
            with self.lock:
                prev = self.versions.get(sid)
                if not prev or prev[1] != old["revision"]:
                    return None
                self.versions.pop(sid)
            result = native("UpdateConversationAnnotations", {
                "cascadeId": sid, "mergeAnnotations": True,
                "annotations": {"permissionPreset": PREFIX + "UNSPECIFIED" if reset else CHANGES[mode]},
            })
            if not isinstance(result, dict):
                return None
            # The App can acknowledge a change before publishing its SQLite
            # summary. Poll only the authorized row. Never repeat the mutation.
            deadline = time.monotonic() + 2.5
            while True:
                raw = lookup()[-1]
                ann = self.field(raw, 15, 2) or b""
                tag = self.field(ann, 19, 0)
                if (reset and tag in (None, 0)) or (not reset and MODES.get(tag) == mode):
                    now, source = view()
                    return now if now["mode"] == mode and (source == "conversation") != reset else None
                if time.monotonic() >= deadline:
                    return None
                time.sleep(.08)
        except Exception:
            with self.lock:
                self.versions.pop(sid, None)
            raise
