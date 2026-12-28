"""Bind a single native terminal prompt to an explicitly delegated desktop Hook."""
from dataclasses import dataclass
import hashlib
import json
import os
from pathlib import Path
import re

from agy_wire import field, desktop_permission, passive_pretools, permission_choices
from bridge_ipc import binding_prefix, claim_path, command_text, empty_marker, readable, unique_fields

ONCE = "PERMISSION_SCOPE_ONCE"
CONVERSATION = "PERMISSION_SCOPE_CONVERSATION"


@dataclass(frozen=True)
class CommandScope:
    root: Path
    identity: str
    owner: str
    state: Path
    session: bool = False
    outside: bool = False


@dataclass(frozen=True)
class CommandOffer:
    reason: str
    suggestion: str
    pattern: str = ""
    scopes: tuple = ()
    default_description: str = ""
    passive_count: int = 0


def display_command(line):
    # This string is displayed verbatim, never reinterpreted as a rule.
    return (isinstance(line,str) and bool(line.strip()) and readable(line)
            and "\ufffd" not in line and len(line.encode()) <= 5000)


def options(args, outside=False):
    """Normalize AGY's uint64 string at the boundary. Never rewrite CommandLine."""
    if (not isinstance(args, dict) or set(args) - {"CommandLine", "WaitMsBeforeAsync",
            "IsDaemon", "BypassSandbox", "toolSummary", "toolAction"}
            or args.get("IsDaemon", False) is not False or args.get("BypassSandbox", False) is not outside
            or not all(isinstance(args.get(k, ""), str) for k in ("toolSummary", "toolAction"))
            or not display_command(args.get("CommandLine"))):
        return
    wait = args.get("WaitMsBeforeAsync")
    if isinstance(wait, str) and re.fullmatch("[1-9][0-9]{0,18}", wait):
        wait = int(wait)
    if "WaitMsBeforeAsync" in args and (type(wait) is not int or not 0 < wait < 2**63):
        return
    return args["CommandLine"], wait


def normalized(args, outside=False):
    details = options(args, outside)
    if details and details[1] is not None:
        return dict(args, WaitMsBeforeAsync=details[1])


def binding(scope, sid, turn, idx, call, args, outside=False):
    # One empty, installation-local marker survives a sidecar restart. It
    # contains no command, path or decision, and cannot authorize another call.
    details = normalized(args, outside)
    if (not scope or outside and not scope.outside or not details or not isinstance(call, str)
            or not 0 < len(call) <= 512 or call.strip()!=call or not readable(call)
            or type(idx) is not int or not int(turn) < idx <= 2**31-1):
        return
    parts = ["native-only", scope.owner, str(scope.root), scope.identity, sid, turn, idx, call, details]
    if outside:
        parts.extend([scope.session, scope.outside])
    digest = hashlib.sha256(json.dumps(parts, sort_keys=True).encode()).hexdigest()
    return scope.state / (binding_prefix("terminal",scope,sid,turn)+digest)


def observe_command(scope, sid, turn, idx, call, args, outside=False):
    marker = binding(scope, sid, turn, idx, call, args, outside)
    if marker and not os.path.lexists(claim_path(scope.state, (sid,turn,call))):
        try:
            os.close(os.open(marker, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600))
        except OSError:
            pass


def raw_command(step, permission, meta, scope, line):
    """Only a real desktop fallback, never a prompt manufactured by a hook."""
    if (not scope or field(step,1,0) != 132 or field(step,140,2) is None
            or field(step,133,2) is not None or field(permission,9,0) not in (None,0)
            or field(permission,12,2) is not None or field(permission,13,2) is not None
            or not desktop_permission(field(permission,6,2)) or field(permission,7,2) != b"zsh"):
        return
    passive_count = passive_pretools(meta)
    filters = permission_choices(permission)
    choices = {():(), (1,):(ONCE,), (1,2):(ONCE,CONVERSATION)}
    if not passive_count or filters not in choices:
        return
    pattern = field(permission,2,2)
    suggestion = field(permission,3,0)
    rule = ""
    description = ""
    if pattern is not None:
        if suggestion != 1 or not pattern or len(pattern)>1024:
            return
        rule = pattern.decode("utf-8")
        if (not re.fullmatch(r"[a-zA-Z0-9_./+-]+(?: [a-zA-Z0-9_./+-]+)*",rule)
                or not (line==rule or line.startswith(rule+" "))):
            return
        # Desktop 2.43.1 can omit the filter on its default native card.
        # Only this verified unfiltered shape can supplement explicit offers.
        description = (field(permission,5,2) or b"").decode() if not filters else ""
    elif suggestion not in (None,2) or filters not in ((),(1,)):
        return
    suggestion = {None:"", 1:"PERSIST_SUGGESTION_TYPE_SUGGESTED", 2:"PERSIST_SUGGESTION_TYPE_BLOCKED"}[suggestion]
    return CommandOffer((field(permission,4,2) or b"").decode(), suggestion, rule, choices[filters],
                        description if description.strip() else "", passive_count)


def command_details(scope, sid, turn, idx, call, step, metadata, offer):
    if (not scope or metadata.get("rootConversationId") != sid
            or metadata.get("parentConversationId") not in ("",None)
            or type(metadata.get("nestingDepth",0)) is not int or metadata.get("nestingDepth",0) != 0
            or step.get("type") != "CORTEX_STEP_TYPE_GENERIC"
            or step.get("status") != "CORTEX_STEP_STATUS_WAITING"
            or set(step) != {"type","status","metadata","requestedInteraction","generic"}
            or set(step["generic"]) != {"args"} or set(step["requestedInteraction"]) != {"permission"}):
        return
    meta = step["metadata"]
    tool = meta["toolCall"]
    if (tool.get("id") != call or tool.get("name") != "run_command" or "modifiedToolCall" in meta
            or set(tool) - {"id","name","argumentsJson","thinkingSignature"}):
        return
    generic = step["generic"]["args"]
    encoded = tool["argumentsJson"]
    if not isinstance(encoded,str) or len(encoded)>65536 or not isinstance(generic,dict):
        return
    args = json.loads(encoded,object_pairs_hook=unique_fields)
    outside = isinstance(args,dict) and args.get("BypassSandbox") is True
    marker = binding(scope, sid, turn, idx, call, args, outside)
    if not marker:
        return
    if outside:
        # AGY serializes Generic.args as string values. The Hook and original
        # tool call both have to carry a real true boolean before comparison.
        if generic.get("BypassSandbox") != "true":
            return
        generic = dict(generic, BypassSandbox=True)
    elif "BypassSandbox" in generic:
        if args.get("BypassSandbox") is not False or generic["BypassSandbox"]!="false":
            return
        generic = dict(generic, BypassSandbox=False)
    if "IsDaemon" in generic:
        # Generic.args uses strings even for this optional boolean. Do not
        # coerce the real Hook input, accept a missing key or permit a daemon.
        if args.get("IsDaemon") is not False or generic["IsDaemon"]!="false":
            return
        generic = dict(generic, IsDaemon=False)
    if normalized(args,outside) != normalized(generic,outside):
        return
    spec = step["requestedInteraction"]["permission"]
    fields = {"resource","persistSuggestionType","reason","actionDescription",
              "triggerSource","shellName","approvalScopeFilter","onceCoversTask"}
    if (spec["resource"] != {"action":"command", "target":args["CommandLine"]}
            or spec.get("onceCoversTask",False) is not False or spec.get("shellName") != "zsh"
            or spec.get("reason","") != offer.reason):
        return
    if (set(spec)-fields-{"suggestedPersistPattern","persistMatchesConversation"}
            or not offer.passive_count or meta.get("preToolHookResults") != [{"decision":"allow"}] * offer.passive_count
            or spec.get("triggerSource") != {"type":"TYPE_DEFAULT_FALLBACK"}
            or spec.get("persistSuggestionType","") != offer.suggestion
            or spec.get("suggestedPersistPattern","") != offer.pattern
            or offer.default_description and (spec.get("actionDescription") != offer.default_description
                or "approvalScopeFilter" in spec)
            or spec.get("persistMatchesConversation",False) is not False
            or spec.get("approvalScopeFilter",[]) != list(offer.scopes)):
        return
    try:
        st = marker.lstat()
    except OSError:
        return
    if not empty_marker(st):
        return
    # A suggestion alone does not authorize any new scope. Only the
    # previously delegated outside+session combination permits a prefix.
    rule = offer.pattern if (outside and scope.session and command_text(args["CommandLine"])
                             and (CONVERSATION in offer.scopes or offer.default_description)) else ""
    return call, "command", scope.root.name, args["CommandLine"], (scope, marker.name, st.st_dev, st.st_ino), outside, rule
