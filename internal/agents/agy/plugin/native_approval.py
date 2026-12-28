"""Bind one live AGY permission and its exact desktop-offered choices."""
from collections import OrderedDict
from dataclasses import dataclass
import difflib
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import threading
import uuid
from link_platform import open_snapshot, owned_by_user
from agy_wire import sole_interaction, desktop_permission, permission_choices
from bridge_ipc import claim_path, interaction_lookup, readable, retire_marker, unique_fields
from native_command import CONVERSATION, command_details, raw_command
from native_directory import directory_details, offered, literal_root


def display(operation, target, content):
    return dict(operation=operation, target=target, content=content, negative="decline",
                target_kind="project" if operation == "command" else "file")


@dataclass(frozen=True)
class Waiting:
    session: str
    turn: str
    trajectory: str
    step: int
    interaction: bytes
    call: str
    operation: str
    name: str
    text: str
    original: object
    directory: str = ""
    dynamic: bool = False
    outside: bool = False
    session_rule: str = ""
    persistent_read: str = ""

    def details(self):
        target = str(Path(self.directory) / self.name) if self.directory else self.name
        result = display(self.operation, target, self.text)
        if self.directory:
            result.update(session_directory=self.directory,
                          directory_access="read" if self.operation == "read" else "write")
        if self.persistent_read:
            result.update(persistent_rule=self.persistent_read, persistent_scope="user")
        if self.outside:
            result["outside_sandbox"] = True
        if self.session_rule:
            result.update(session_rule=self.session_rule, allow_session=True)
        return result


def file_snapshot(p, limit=1024*1024, owned=False):
    """Do not follow links. Pin the file identity and complete original bytes."""
    if not p.is_absolute() or p.resolve() != p or p.is_symlink():
        raise ValueError()
    try:
        st = p.lstat()
    except FileNotFoundError:
        return None
    if (not stat.S_ISREG(st.st_mode) or st.st_nlink != 1 or st.st_size > limit
            or owned and not owned_by_user(st)):
        raise ValueError()
    with open_snapshot(p) as f:
        if not os.path.samestat(st, os.fstat(f.fileno())):
            raise ValueError()
        data = f.read(limit + 1)
    after = p.lstat()
    if (len(data) != st.st_size or not os.path.samestat(st, after) or after.st_nlink != 1
            or st.st_mtime_ns != after.st_mtime_ns or st.st_ctime_ns != after.st_ctime_ns):
        raise ValueError()
    return (st.st_dev, st.st_ino, st.st_mtime_ns, st.st_ctime_ns, hashlib.sha256(data).digest()), data


def file_state(p):
    snapshot = file_snapshot(p)
    return snapshot[0] if snapshot else None


SOURCE_SUFFIXES = frozenset((
    ".md", ".txt", ".py", ".go", ".rs", ".js", ".mjs", ".ts", ".tsx", ".jsx", ".vue",
    ".c", ".cpp", ".cc", ".h", ".hpp", ".kt", ".java", ".swift", ".rb", ".css", ".html",
))
SENSITIVE = re.compile(r"(?i)secret|credential|passwd|password|passphrase|private|token|api[-_ .]?key|"
                       r"keystore|keychain|vault|id[_-](?:rsa|ed25519)|(?:^|[_. -])(?:env|auth|keys?)(?:[_. -]|$)")


def safe_source(value):
    return (readable(value.replace("\n", "").replace("\t", ""))
            and not re.search(r"(?i)-----BEGIN [A-Z ]*PRIVATE KEY|(?:password|passwd|api[_-]?key|secret|"
                              r"""credential|token|authorization|passphrase)\s*['"]?\s*[:=]""", value))


def edit_details(args, root):
    """One literal, unique edit of an existing small UTF-8 source file."""
    if not root or not isinstance(args, dict) or set(args) != {"Path", "Target", "Replacement"}:
        return
    path, target, replacement = args["Path"], args["Target"], args["Replacement"]
    if (not all(isinstance(v, str) for v in (path, target, replacement)) or not target.strip()
            or target == replacement or len(target.encode()) + len(replacement.encode()) > 16384
            or not safe_source(target) or not safe_source(replacement)):
        return
    p = Path(path)
    if (str(p) != path or not p.is_absolute() or p.parent != root or root.resolve(strict=True) != root
            or not re.fullmatch(r"[\w-][\w .-]{0,128}", p.name) or p.suffix.lower() not in SOURCE_SUFFIXES
            or SENSITIVE.search(p.name) or SENSITIVE.search(root.name) or any(n.startswith(".") for n in root.parts)):
        return
    try:
        snapshot = file_snapshot(p, limit=65536, owned=True)
        if not snapshot:
            return
        original, data = snapshot
        old = data.decode("utf-8")
    except (ValueError, OSError):
        return
    pos = old.find(target)
    if pos < 0 or old.find(target, pos+1) >= 0 or not safe_source(old) or old.count("\n") > 4096:
        return
    new = old[:pos] + replacement + old[pos+len(target):]
    if not safe_source(new) or new.count("\n") > 4096:
        return
    # Restrict disclosure to the affected lines, including the POSIX marker
    # for a missing final newline. Neither absolute paths nor temp files.
    lines = difflib.unified_diff(old.splitlines(True), new.splitlines(True),
                                 fromfile="a/"+p.name, tofile="b/"+p.name, n=0)
    patch = "".join(line if line.endswith("\n") else line+"\n\\ No newline at end of file\n" for line in lines)
    if not patch or len(patch.encode()) > 32768 or len(json.dumps(patch,ensure_ascii=False).encode()) > 60000:
        return
    binding = hashlib.sha256(json.dumps(args, sort_keys=True).encode()).digest()
    return p.name, patch, (original, binding)


def file_details(args, root):
    if (not {"Path", "Content"} <= set(args) <= {"Path", "Content", "Overwrite", "Append"}
            or args.get("Append",False) is not False or type(args.get("Overwrite",False)) is not bool):
        return
    target, text = args["Path"], args["Content"]
    if not isinstance(text, str) or len(text.encode()) > 4096 or re.search(r"[\x00-\x08\x0b\x0c\x0e-\x1f\u202a-\u202e\u2066-\u2069]", text):
        return
    p = Path(target)
    if (not p.is_absolute() or p.parent != root or not re.fullmatch(r"[\w-][\w .-]{0,100}\.(md|txt)", p.name)
            or str(p) != target or root.resolve(strict=True) != root or not root.is_dir()):
        return
    original = file_state(p)
    if (original is not None) != args.get("Overwrite",False):
        return
    return p.name, text, original


def eligible(step, root, edit_root=None):
    """Only a complete create, explicit overwrite or separately delegated edit."""
    if (step.get("type") != "CORTEX_STEP_TYPE_GENERIC" or step.get("status") != "CORTEX_STEP_STATUS_WAITING"
            or "runCommand" in step):
        return
    request = step.get("requestedInteraction") or {}
    if set(request) != {"permission"}:
        return
    spec = request["permission"]
    scope = spec.get("approvalScopeFilter", [])
    if not isinstance(scope, list) or (scope and "PERMISSION_SCOPE_ONCE" not in scope):
        return
    if (spec.get("onceCoversTask", False) is not False or "workflowCall" in spec or step.get("completedInteractions")
            or spec.get("triggerSource") != {"type":"TYPE_DEFAULT_FALLBACK"}
            or spec.get("persistMatchesConversation",False) is not False
            or set(spec) - {"triggerSource","resource","approvalScopeFilter","onceCoversTask","reason",
                            "actionDescription","persistSuggestionType","suggestedPersistPattern","persistMatchesConversation"}
            or any(r != {"decision":"allow"} for r in step["metadata"].get("preToolHookResults",[]))):
        return
    tool = step["metadata"]["toolCall"]
    if (not tool.get("id") or "modifiedToolCall" in step["metadata"]
            or tool.get("originalName", tool["name"]) != tool["name"]):
        return
    if set(step["generic"]) != {"args"}:
        return
    args = step["generic"]["args"]
    if "argumentsJson" in tool:
        encoded = tool["argumentsJson"]
        if not isinstance(encoded,str) or len(encoded)>65536:
            return
        original = json.loads(encoded, object_pairs_hook=unique_fields)
        if not isinstance(original,dict):
            return
        for key in ("Overwrite", "Append"):
            if key in original and type(original[key]) is bool and args.get(key)==json.dumps(original[key]):
                args = dict(args, **{key:original[key]})
        if json.dumps(original,sort_keys=True) != json.dumps(args,sort_keys=True):
            return
    if spec["resource"] != {"action": "write_file", "target": args["Path"]}:
        return
    if tool["name"] == "edit_file" and edit_root:
        details = edit_details(args, edit_root)
        if details:
            return tool["id"], "replace", *details
    elif tool["name"] == "write_file" and root:
        details = file_details(args, root)
        if details:
            return tool["id"], "create" if details[2] is None else "overwrite", *details


class NativeApprovals:
    """Only the host owns the pending step. Keep revocable references in memory."""
    def __init__(self, root, field, state_root=None, edit_root=lambda: None, command_scope=lambda: None,
                 directory_scope=lambda: None, read_scope=lambda: None, dynamic_scope=None):
        self.root = Path(root) if root else None
        self.edit_root = edit_root
        self.command_scope = command_scope
        self.directory_scope = directory_scope
        self.read_scope = read_scope
        self.dynamic_scope = dynamic_scope
        self.field = field
        self.state_root = state_root
        self.lock = threading.Lock()
        self.instance = str(uuid.uuid4())
        self.cards = OrderedDict()

    def file_scope(self,path,read):
        fixed = self.read_scope() if read else self.directory_scope()
        return fixed or (self.dynamic_scope(path,read) if self.dynamic_scope else None)

    def target(self, raw, turn):
        # A single CascadeTrajectorySummary.waiting_steps entry. Multiple
        # pending or unsupported actions stay visible in AGY only.
        if not (self.dynamic_scope or self.root or self.edit_root() or self.command_scope() or self.directory_scope() or self.read_scope()) or not raw or len(raw) > 2**20:
            return
        item = self.field(raw, 8, 2)
        if not item:
            return
        trajectory = self.field(raw, 4, 2).decode("ascii")
        if str(uuid.UUID(trajectory)) != trajectory:
            return
        idx = self.field(item, 2, 0) or 0
        step = self.field(item, 1, 2)
        # Current desktop files use GENERIC (132). A legacy summary can
        # omit the type. RUN_COMMAND (21 / field 28) is never a file grant.
        if (idx <= int(turn) or self.field(step, 4, 0) != 9 or self.field(step, 1, 0) not in (None,132)
                or self.field(step, 28, 2) is not None or self.field(step, 147, 2) is not None):
            return
        request = self.field(step, 56, 2)
        permission = sole_interaction(request, 21)
        if (not permission or self.field(permission, 10, 0) not in (None,0)
                or self.field(permission, 11, 2) is not None):
            return
        # The summary can omit details. Any action or target it does contain
        # must agree with the independently read full, current step.
        resource = self.field(permission, 1, 2)
        action = self.field(resource,1,2) if resource else None
        path = None
        if resource is not None:
            if action not in (b"write_file",b"read_file",b"command"):
                return
            path = self.field(resource,2,2).decode("utf-8")
            if not path:
                return
        meta = self.field(step, 5, 2)
        tool = self.field(meta, 4, 2)
        call = self.field(tool, 1, 2).decode("utf-8")
        name = self.field(tool, 2, 2)
        if (not call or self.field(meta, 29, 2) is not None
                or self.field(tool,9,2) not in (None,name)):
            return
        offer = None
        directory = None
        if action == b"command":
            offer = raw_command(step,permission,meta,self.command_scope(),path)
            if name != b"run_command" or not offer:
                return
        elif action == b"read_file":
            # Check both views of an editable file or a suggested directory.
            # A phone never supplies a replacement path.
            directory = self.file_scope(path,True)
            if name != b"read_file" or not directory or Path(path).parent != directory.root:
                return
            offer = offered(directory, step, permission, meta, read_only=True)
            if not offer:
                return
        elif name not in (None,b"edit_file",b"write_file"):
            return
        elif action == b"write_file" and name == b"write_file":
            candidate = self.file_scope(path,False)
            if candidate and Path(path).parent == candidate.root:
                offer = offered(candidate, step, permission, meta)
                if not offer:
                    return
                directory = candidate
        if action != b"command" and not directory:
            source = self.field(permission,6,2)
            choices = permission_choices(permission)
            if (source is not None and not desktop_permission(source)
                    or choices and 1 not in choices or self.field(permission,9,0) not in (None,0)
                    or self.field(permission,12,2) is not None or self.field(permission,13,2) is not None):
                return
        anchor = hashlib.sha256(step).digest()
        return trajectory, idx, call, anchor, name, path, offer, directory

    def inspect(self, sid, turn, lookup, native):
        try:
            target = self.target(lookup(), turn)
            if not target:
                return
            trajectory, idx, call, anchor, name, path, offer, directory = target
            meta = interaction_lookup(native, "GetConversationMetadata", {"conversationId": sid})
            origin = meta.get("metadata", {})
            if (meta.get("trajectoryId") != trajectory or meta.get("numSteps") != idx + 1
                    or origin.get("rootConversationId",sid) != sid or origin.get("parentConversationId")
                    or origin.get("nestingDepth",0) != 0):
                return
            row, = interaction_lookup(native, "GetCascadeTrajectorySteps", {
                "cascadeId": sid, "stepOffset": idx, "disableRehydration": True,
            })["steps"]
            if name is not None and name.decode() != row["metadata"]["toolCall"]["name"]:
                return
            if path is not None and row["requestedInteraction"]["permission"]["resource"]["target"] != path:
                return
            if name == b"run_command":
                scope = self.command_scope()
                details = command_details(scope, sid, turn, idx, call, row, meta["metadata"], offer)
                if not details or self.target(lookup(),turn) != target or self.command_scope() != scope:
                    return
                return Waiting(sid, turn, trajectory, idx, anchor, *details[:5], outside=details[5], session_rule=details[6])
            if directory:
                read_only = name == b"read_file"
                details = directory_details(directory, sid, turn, idx, call, row, meta["metadata"], read_only, offer)
                if not details or self.target(lookup(), turn) != target or self.file_scope(path,read_only) != directory:
                    return
                rule = ""
                if read_only and offer.default_description and directory.persistent_read and not directory.dynamic:
                    candidate = "read_file(" + path + ")"
                    if len(candidate.encode()) <= 1024:
                        rule = candidate
                return Waiting(sid, turn, trajectory, idx, anchor, *details,
                               directory=str(directory.root), dynamic=directory.dynamic, persistent_read=rule)
            root = self.edit_root()
            details = eligible(row, self.root, root)
            if (not details or details[0] != call or self.target(lookup(), turn) != target
                    or details[1] == "replace" and self.edit_root() != root):
                return
            return Waiting(sid, turn, trajectory, idx, anchor, *details)
        except (KeyError, TypeError, ValueError, IndexError, AttributeError):
            return

    def discard(self, sid):
        with self.lock:
            self.cards.pop(sid, None)

    def read(self, sid, turn, lookup, native):
        with self.lock:
            previous = self.cards.get(sid)
        req = self.inspect(sid, turn, lookup, native)
        with self.lock:
            latest = self.cards.get(sid)
            if latest is not previous and (not latest or latest[0] != req):
                raise ConnectionError("approval changed during read")
            if not req:
                self.cards.pop(sid, None)
                return
            return self.card(req)

    def card(self, req):
        sid, turn = req.session, req.turn
        if self.state_root and os.path.lexists(claim_path(self.state_root, (sid, turn, req.call))):
            return
        existing = self.cards.get(sid)
        if existing and existing[0] == req:
            return existing[1]
        card = dict(approval_id=str(uuid.uuid4()), instance_id=self.instance, session_id=sid,
                    turn_id=turn, call_id=str(uuid.uuid4()), host_managed=True, expires_at_ms=0)
        card["details"] = req.details()
        self.cards[sid] = (req, card)
        self.cards.move_to_end(sid)
        if len(self.cards) > 128:
            self.cards.popitem(last=False)
        return card

    def decide(self, body, lookup, native):
        sid = body["session_id"]
        with self.lock:
            item = self.cards.get(sid)
        if not item or not item[1]:
            return False
        req, card = item
        choice = body.get("choice")
        levels=body.get("directory_levels",0)
        if type(levels)!=int or levels<0 or levels and (not req.dynamic or choice!="directory_session"):
            return False
        permission = {"allow": choice == "once", "scope": "PERMISSION_SCOPE_ONCE"}
        if choice == "directory_session" and req.directory and req.operation in ("create","read"):
            action = "read_file" if req.operation == "read" else "write_file"
            selected=Path(req.directory)
            if levels>=len(selected.parts):
                return False
            for _ in range(levels):
                selected=selected.parent
            if not literal_root(selected):
                return False
            permission = {"allow": True, "scope": "PERMISSION_SCOPE_CONVERSATION",
                          "persistGrants": {"allow": [action + "(" + str(selected) + ")"]}}
        elif choice == "session" and req.operation == "command" and req.session_rule:
            permission = {"allow": True, "scope": CONVERSATION,
                          "persistGrants": {"allow": ["command(" + req.session_rule + ")"]}}
        elif choice == "persistent" and req.operation == "read" and req.persistent_read and not req.dynamic:
            # The desktop's Always choice saves this literal file for the
            # current user. No parent, command, or client-supplied rule.
            permission = {"allow": True, "scope": "PERMISSION_SCOPE_GLOBAL",
                          "persistGrants": {"allow": [req.persistent_read]}}
        elif choice not in ("once", "deny"):
            return False
        keys = ("approval_id", "session_id", "instance_id", "turn_id", "call_id")
        if set(body) != ({*keys,"choice","directory_levels"} if levels else {*keys,"choice"}) or any(card[key] != body.get(key) for key in keys):
            return False
        if self.inspect(sid, req.turn, lookup, native) != req:
            with self.lock:
                if self.cards.get(sid) is item:
                    self.cards.pop(sid, None)
            return False
        # No retries after a lost response. All native identifiers and the
        # operation come from the checked live step, never the phone.
        with self.lock:
            if self.cards.get(sid) is not item:
                return False
            if self.state_root:
                try:
                    claim_path(self.state_root, (sid, req.turn, req.call)).open("xb").close()
                except FileExistsError:
                    return False
                if req.operation == "command" or req.directory:
                    retire_marker(req.original)
            self.cards[sid] = (req, None)
        result = native("HandleCascadeUserInteraction", {
            "cascadeId": sid,
            "interaction": {
                "trajectoryId": req.trajectory, "stepIndex": req.step,
                "permission": permission,
            },
        })
        if result != {}:
            raise ValueError("unconfirmed decision")
        return True
