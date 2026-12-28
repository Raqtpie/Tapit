"""Bind an original directory request to its current tool and filesystem target."""
from dataclasses import dataclass
import hashlib
import json
import os
from pathlib import Path
import re
import stat

from link_platform import owned_by_user
from agy_wire import field, desktop_permission, passive_pretools, permission_choices
from bridge_ipc import binding_prefix, claim_path, empty_marker, readable, unique_fields


@dataclass(frozen=True)
class DirectoryScope:
    root: Path
    identity: str
    owner: str
    state: Path
    dynamic: bool = False
    persistent_read: bool = False


@dataclass(frozen=True)
class DirectoryOffer:
    # Only the editable, unfiltered desktop file card supports saving an
    # exact read. The separate explicit directory offer is session-only.
    passive_count: int
    default_description: str = ""


def literal_root(root):
    # Host grants are expressions. Never allow wildcards or rule syntax
    # inside the exact directory the user will see and confirm.
    path = str(root)
    return (root.is_absolute() and len(root.parts) >= 3 and len(path.encode()) <= 1024
            and readable(path) and not any(c in path for c in "\\:*?[](){},|")
            and all(p == p.strip() and not p.startswith(".") and not p.endswith(".") for p in root.parts))


def scope_for_path(scope, path, owner, state):
    """Resolve only the parent of the current host request; never enumerate files."""
    if scope or not owner or not isinstance(path, str):
        return scope
    p = Path(path)
    if (str(p) != path or not literal_root(p.parent) or len(path.encode()) > 1024
            or not readable(path) or not p.name or p.name.startswith(".") or p.name != p.name.strip()):
        return
    try:
        st = p.parent.lstat()
        if not stat.S_ISDIR(st.st_mode) or p.parent.resolve(strict=True) != p.parent:
            return
        return DirectoryScope(p.parent, f"{st.st_dev}:{st.st_ino}", owner, state, True)
    except (OSError, RuntimeError):
        return


def _marker(scope, sid, turn, idx, call, args):
    if (not scope or type(idx) is not int or not int(turn) < idx <= 2**31-1
            or not isinstance(call,str) or not call or call.strip()!=call or not readable(call) or len(call)>512
            or not isinstance(args,dict) or not {"Path","Content"} <= set(args) <= {"Path","Content","Overwrite"}
            or args.get("Overwrite",False) is not False):
        return
    path, text = args["Path"], args["Content"]
    if (not isinstance(text,str) or not isinstance(path,str) or len(text.encode())>4096
            or not readable(text.replace("\n","").replace("\r","").replace("\t",""))):
        return
    p = Path(path)
    if (str(p)!=path or p.parent!=scope.root or not literal_root(scope.root)
            or not scope.dynamic and not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_-]{0,80}\.(md|txt)",p.name)):
        return
    try:
        p.lstat()
        return
    except FileNotFoundError:
        pass
    except OSError:
        return
    parts = [scope.owner,scope.identity,str(scope.root),sid,turn,idx,call,args]
    digest = hashlib.sha256(json.dumps(parts,sort_keys=True).encode()).hexdigest()
    return scope.state/(binding_prefix("directory",scope,sid,turn)+digest)


def observe(scope, sid, turn, idx, call, args):
    """Passive only. This does not request, approve, or modify any host policy."""
    _remember(_marker(scope,sid,turn,idx,call,args), scope, sid, turn, call)


def _remember(marker, scope, sid, turn, call):
    if marker and not os.path.lexists(claim_path(scope.state,(sid,turn,call))):
        try:
            os.close(os.open(marker,os.O_WRONLY|os.O_CREAT|os.O_EXCL,0o600))
        except OSError:
            pass


def _read_marker(scope, sid, turn, idx, call, args):
    """Pin a single existing file by metadata. Tapit never reads its contents."""
    if (not scope or not literal_root(scope.root) or type(idx) is not int or not int(turn) < idx <= 2**31-1
            or not isinstance(call,str) or not call or call.strip()!=call or not readable(call) or len(call)>512
            or not isinstance(args,dict) or set(args)!={"Path"} or not isinstance(args["Path"],str)):
        return
    p = Path(args["Path"])
    if (str(p)!=args["Path"] or p.parent!=scope.root or len(args["Path"].encode())>1024
            or not scope.dynamic and not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_-]{0,80}\.(md|txt)",p.name)):
        return
    try:
        st = p.lstat()
        if (not stat.S_ISREG(st.st_mode) or not owned_by_user(st)
                or st.st_nlink!=1 or p.resolve(strict=True)!=p):
            return
    except (OSError, RuntimeError):
        return
    identity = [st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns]
    parts = [scope.owner, scope.identity, str(scope.root), sid, turn, idx, call, args, identity]
    if scope.persistent_read:
        parts.append("persistent_read")
    digest = hashlib.sha256(json.dumps(parts,sort_keys=True).encode()).hexdigest()
    return scope.state/(binding_prefix("readonly",scope,sid,turn)+digest)


def observe_read(scope, sid, turn, idx, call, args):
    _remember(_read_marker(scope,sid,turn,idx,call,args), scope, sid, turn, call)


def offered(scope, step, permission, meta, read_only=False):
    # The observed desktop offer has the default permission trigger and a
    # fully passive PreToolUse chain. Never infer options from just a path.
    if not scope or field(step,1,0)!=132 or field(step,140,2) is None or field(step,133,2) is not None:
        return False
    source=field(permission,6,2)
    passive_count=passive_pretools(meta)
    choices=permission_choices(permission)
    if (not desktop_permission(source) or not passive_count or field(permission,7,2) is not None
            or field(permission,9,0) not in (None,0)
            or field(permission,12,2) is not None or field(permission,13,2) is not None):
        return False
    if read_only and not choices:
        # In Desktop 2.43.1 the default Read card is editable and starts
        # with the original file. A dynamic offer is bound to that file's
        # immediate parent by the Hook. Only an explicit directory_session
        # decision may select an ancestor, never a persistent decision.
        description = (field(permission,5,2) or b"").decode()
        if (description.strip() and field(permission,2,2) is None
                and field(permission,3,0) is None and field(permission,4,2) is None):
            return DirectoryOffer(passive_count, description)
        return
    if (choices==((1,2) if read_only else ()) and field(permission,2,2)==str(scope.root).encode()
            and field(permission,3,0)==1):
        return DirectoryOffer(passive_count)


def directory_details(scope,sid,turn,idx,call,row,meta,read_only,offer):
    if (not scope or meta.get("rootConversationId")!=sid or meta.get("parentConversationId") not in (None,"")
            or type(meta.get("nestingDepth",0)) is not int or meta.get("nestingDepth",0)!=0
            or set(row)!={"type","status","metadata","generic","requestedInteraction"}
            or row["type"]!="CORTEX_STEP_TYPE_GENERIC" or row["status"]!="CORTEX_STEP_STATUS_WAITING"
            or set(row["generic"])!={"args"} or set(row["requestedInteraction"])!={"permission"}):
        return
    data=row["metadata"]
    tool=data["toolCall"]
    action="read_file" if read_only else "write_file"
    if (tool.get("id")!=call or tool.get("name")!=action or "modifiedToolCall" in data
            or set(tool)-{"id","name","argumentsJson","thinkingSignature"}
            or not offer or data.get("preToolHookResults") != [{"decision":"allow"}] * offer.passive_count):
        return
    encoded=tool["argumentsJson"]
    if not isinstance(encoded,str) or len(encoded)>65536:
        return
    args=json.loads(encoded,object_pairs_hook=unique_fields)
    marker=(_read_marker if read_only else _marker)(scope,sid,turn,idx,call,args)
    # Generic.args is map<string,string>. The tool call and the local Hook
    # must each carry a real JSON boolean when Overwrite is present.
    if not marker or row["generic"]["args"] != (dict(args,Overwrite="false") if "Overwrite" in args else args):
        return
    spec=row["requestedInteraction"]["permission"]
    default_read = read_only and offer.default_description
    if default_read and (set(spec)!={"resource","actionDescription","triggerSource"}
                         or spec["actionDescription"]!=offer.default_description):
        return
    scopes=["PERMISSION_SCOPE_ONCE","PERMISSION_SCOPE_CONVERSATION"] if read_only and not default_read else []
    if (set(spec)-{"resource","suggestedPersistPattern","persistSuggestionType","actionDescription","reason",
                   "triggerSource","approvalScopeFilter","persistMatchesConversation","onceCoversTask"}
            or spec["resource"]!={"action":action,"target":args["Path"]}
            or not default_read and (spec.get("suggestedPersistPattern")!=str(scope.root)
                or spec.get("persistSuggestionType")!="PERSIST_SUGGESTION_TYPE_SUGGESTED")
            or spec.get("triggerSource")!={"type":"TYPE_DEFAULT_FALLBACK"}
            or spec.get("approvalScopeFilter",[])!=scopes or spec.get("persistMatchesConversation",False) is not False
            or spec.get("onceCoversTask",False) is not False):
        return
    try:
        st=marker.lstat()
    except OSError:
        return
    if empty_marker(st):
        binding=(scope,marker.name,st.st_dev,st.st_ino)
        if read_only:
            return call,"read",args["Path"],"",binding
        return call,"create",Path(args["Path"]).name,args["Content"],binding
