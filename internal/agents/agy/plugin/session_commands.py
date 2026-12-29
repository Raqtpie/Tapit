"""Session-bound native slash skills. No agentapi or text fallback."""
from collections import Counter, OrderedDict
import hashlib
import json
import re
import threading
import time
import uuid

from bridge_ipc import readable
from link_rpc import LinkFailure
from presets import idle_root
from session_access import GENERAL, OUTSIDE, canonical
from session_actions import host_root


# Desktop 2.43.1 GetSlashCommands is the effective menu. Do not merge in
# disabled/shadowed files from GetAllSkills or discover commands from disk.
SKILL = "SLASH_COMMAND_TYPE_SKILL"
NAME = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}")
RESERVED = frozenset("""
    model effort sessions details help login logout credentials creds permissions
    permission approve approval plugin plugins mcp settings config hooks upgrade
    add-dir projects new open fork rewind resume rename delete archive clear
    remote-control shell terminal exec bash run-command
""".split())


def _name(row):
    info = row.get("info") if isinstance(row, dict) else None
    value = info.get("name") if isinstance(info, dict) else None
    if not isinstance(value, str):
        return ""
    name = value[1:] if value.startswith("/") else value
    return name if NAME.fullmatch(name) else ""


def _skill(row, name):
    info = row["info"]
    # SYSTEM commands include local navigation, credentials and settings.
    # Do not reinterpret them as prompts, even if they have modelFacingText.
    if (info.get("type") != SKILL or name.lower().split(":")[-1] in RESERVED
            or any(item.get(k) for item in (info, row) for k in ("disabled", "disableSlashCommand"))):
        return
    args = row.get("arguments", [])
    if not isinstance(args, list) or len(args) > 1:
        return
    if args:
        arg = args[0]
        if (not isinstance(arg, dict) or not isinstance(arg.get("name"), str)
                or not NAME.fullmatch(arg["name"]) or type(arg.get("required", False)) is not bool
                or not isinstance(arg.get("defaultValue", ""), str)):
            return
    description = row.get("description") or row.get("title") or ""
    if (not isinstance(description, str) or not readable(description)
            or len(description.encode()) > 512 or re.search(r"(?:^|\s)(?:/|~/|file:)", description)):
        description = ""
    return dict(name=name, source="skill", args=bool(args), description=description.strip())


def _digest(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True, allow_nan=False).encode()).digest()


def _binding(actions, sid, project):
    if not canonical(sid) or not actions.private() or not actions.authorized(sid):
        raise ValueError()
    owner = actions.access.owner_id()
    row = actions.index.root_row(sid)
    if not owner or not row:
        raise ValueError()
    pid, count, modified, raw = row
    if pid != project or not (canonical(pid) or pid == GENERAL):
        raise ValueError()
    trajectory, _ = idle_root(raw, sid, pid, count, OUTSIDE)
    return owner, pid, count, modified, trajectory, hashlib.sha256(raw).hexdigest()


def _discover(actions, sid, project, binding):
    _, pid, count, _, trajectory, _ = binding
    live = actions.native("GetConversationMetadata", {"conversationId": sid})
    if not host_root(live, sid, pid, count, trajectory):
        raise ValueError()
    # Only the current desktop root may select the project and search paths.
    request = {"cascadeId": sid}
    if pid != GENERAL:
        request["projectId"] = pid
    uris = live["metadata"].get("workspaceUris", [])
    if (not isinstance(uris, list) or len(uris) > 128 or
            any(not isinstance(u, str) or not u.startswith("file:///") or not readable(u) for u in uris)):
        raise ValueError()
    if uris:
        request["workspaceUris"] = uris
    reply = actions.native("GetSlashCommands", request)
    rows = reply.get("commands", []) if isinstance(reply, dict) else None
    if not isinstance(rows, list):
        raise ValueError()
    duplicates = Counter(_name(row).lower() for row in rows)
    # A nonce indexes only this digest. Host skill bodies, defaults and paths
    # stay in this request, including when an offer awaits user confirmation.
    result = {}
    total = 0
    for row in rows:
        name = _name(row)
        if not name or duplicates[name.lower()] != 1:
            continue
        item = _skill(row, name)
        if item:
            total += 1
            if len(result) < 192:
                result[_digest([sid, project, binding, request, row])] = (item, row)
    return result, total > len(result)


def _invocation(row, text):
    if not isinstance(text, str) or len(text.encode()) > 4096 or "\x00" in text:
        raise ValueError()
    # The native oneof is TextOrScopeItem.item -> ContextScopeItem.slashCommand.
    # Both the full info and argument names must come from the fresh host menu.
    command = {"info": row["info"]}
    if row.get("arguments"):
        arg = row["arguments"][0]
        value = text if text.strip() else arg.get("defaultValue", "")
        if (arg.get("required") and not value.strip()) or len(value.encode()) > 4096 or "\x00" in value:
            raise ValueError()
        if value:
            command["argumentValues"] = {arg["name"]: value}
    elif text:
        raise ValueError()
    return {"item": {"slashCommand": command}}


class SessionCommands:
    def __init__(self):
        self.lock = threading.Lock()
        self.pending = OrderedDict()

    def handle(self, op, body, actions):
        sid, project = body["session_id"], body.get("project", "")
        read = op == "session.commands.read"
        fields = {"session_id", "project"}
        if not read:
            key = body.get("id")
            if op != "session.command" or not canonical(key) or body.get("confirmed") is not True:
                return
            fields.update(("id", "confirmed", "args"))
        if set(body) - fields:
            return
        binding = _binding(actions, sid, project)
        if not read:
            with self.lock:
                offer = self.pending.pop(key, None)
            if not offer or offer[0:2] != (sid, project) or time.monotonic() - offer[2] > 300:
                return
        skills, incomplete = _discover(actions, sid, project, binding)
        turn, state, step, _ = actions.current(sid)
        previous = actions.submissions.read(sid)
        if (state == "running" or previous and actions.submissions.active(sid, previous, turn, state, step)
                or _binding(actions, sid, project) != binding):
            return
        if read:
            items = []
            with self.lock:
                for digest, (item, _) in skills.items():
                    key = str(uuid.uuid4())
                    self.pending[key] = (sid, project, time.monotonic(), digest)
                    items.append(dict(item, id=key))
                while len(self.pending) > 4096:
                    self.pending.popitem(last=False)
            return dict(command_list=dict(session_id=sid, project=project, items=items, incomplete=incomplete))
        if offer[3] not in skills:
            return
        _, row = skills[offer[3]]
        item = _invocation(row, body.get("args", ""))
        # Mark phone provenance before submitting. A lost acknowledgement must
        # not allow a second request or re-route it through plain message.send.
        actions.submissions.record(sid, key, turn, structured=True)
        response = actions.native("SendUserCascadeMessage", {
            "cascadeId": sid, "items": [item], "clientMessageId": key, "propagateError": True,
        })
        if response != {}:
            raise LinkFailure("send_unconfirmed")
        return dict(command_result=dict(session_id=sid, project=project, id=key, started=True))
