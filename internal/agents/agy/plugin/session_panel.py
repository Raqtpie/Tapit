"""Read-only conversation overview. Never resume a cascade or look up a URL."""
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
from urllib.parse import unquote, urlsplit

from agy_wire import field, repeated, visible
from bridge_ipc import readable, unique_fields
from session_access import GENERAL, OUTSIDE, canonical, project_descriptor
from session_index import indexed_project, root_filter
from session_worktree import environment_uri
from telemetry import basename, generation

# CascadeTrajectorySummary.source and .trajectory_type are distinct enums.
JETBOX, SUBAGENT, SIDE_QUESTION = 18, 16, 22
IDLE = "CASCADE_RUN_STATUS_IDLE"
STEP_STATUS = {1: "pending", 2: "running", 3: "completed", 6: "cancelled",
               7: "failed", 8: "running", 9: "pending", 11: "pending", 12: "cancelled"}


def _text(raw, number):
    return (field(raw, number, 2) or b"").decode()


def _label(value, limit=512):
    if isinstance(value, str) and readable(value) and len(value.encode()) <= limit:
        return value.strip()
    return ""


class _Panel:
    def __init__(self, sid, project, redact):
        self.sid, self.project = sid, project
        self.redact = redact
        self.items = {}
        self.incomplete = False
        self.remaining = 192 << 10  # Both Link and the phone have a 256 KiB envelope.

    def add(self, kind, key, title, **attrs):
        # IDs are opaque display keys. Only independently addressable roots
        # below get an actual session_id and project.
        identity = hashlib.sha256((self.sid + "/" + kind + "/" + key).encode()).hexdigest()
        if identity in self.items:
            return
        if not _label(title) or len(self.items) >= 256:
            self.incomplete = True
            return
        item = dict(kind=kind, id=identity, title=title.strip(), **attrs)
        encoded = json.dumps(item, ensure_ascii=False)
        cost = len(encoded.encode()) + 2 + 5 * sum(encoded.count(c) for c in "<>&")
        if cost > self.remaining:
            self.incomplete = True
            return
        self.remaining -= cost
        self.items[identity] = item


def _summary(raw, project, root, parent=""):
    """Check the native anchors as well as the flattened index membership."""
    meta = field(raw, 17, 2) or b""
    ann = field(raw, 15, 2) or b""
    allowed = (b"", OUTSIDE.encode()) if project == GENERAL else (project.encode(),)
    if (field(ann, 4, 0) or any(field(raw, k, 0) for k in (23, 27, 33))
            or field(meta, 23, 2) is not None  # Remote cache or remote-controlled session.
            or any(field(m, k, 2) not in (None, *allowed) for m, k in ((meta, 18), (ann, 23)))
            or _text(meta, 5) != parent or _text(meta, 6) not in ("", root)
            or (field(meta, 17, 0) or 0) != int(bool(parent))
            or parent and _text(meta, 6) != root
            or not parent and (field(meta, 8, 2) is not None
                               or field(raw, 20, 0) not in (None, 0, JETBOX))):
        raise ValueError()
    return meta, ann


def _root(index, panel):
    with index.db(index.source/"conversation_summaries.db") as conn:
        columns = {r[1] for r in conn.execute("PRAGMA table_info(conversation_summaries)")}
        raw = "NULL"
        local = "nesting_depth=0 AND coalesce(source,'')='' AND coalesce(killed,0)=0" + root_filter(conn)
        if "raw_summary" in columns:
            # Treat an oversized or malformed record differently from an
            # older index that has not populated raw_summary at all.
            raw = "CASE WHEN length(raw_summary)<=1048576 THEN raw_summary END"
            local += " AND (raw_summary IS NULL OR (typeof(raw_summary)='blob' AND length(raw_summary)<=1048576))"
        workspaces = "substr(workspace_uris,1,65537)" if "workspace_uris" in columns else "NULL"
        # Check duplicates before filtering. A CLI/child row with the same
        # identity makes this snapshot unsafe even if the other row is local.
        row, = conn.execute(f"""SELECT {indexed_project(conn)},step_count,{raw},{workspaces},{local}
                FROM conversation_summaries WHERE conversation_id=? LIMIT 2""", (panel.sid,)).fetchall()
    pid, count, raw, uris, local = row
    if (not local or pid == GENERAL or (GENERAL if pid in ("", None, OUTSIDE) else pid) != panel.project
            or type(count) is not int or not 0 <= count < 1 << 31):
        raise ValueError()
    meta, ann = _summary(raw or b"", panel.project, panel.sid)
    if not raw:
        panel.incomplete = True
    elif field(raw, 2, 0) not in (None, count):
        raise ValueError()
    return columns, count, raw or b"", uris, meta, ann


def _activity(raw, status, busy, agent):
    if status == "CASCADE_RUN_STATUS_RUNNING" or busy:
        return "running"
    if status != IDLE:
        return "unknown"
    if field(raw, 25, 0) or field(raw, 28, 0) == 2:
        return "cancelled"
    if field(raw, 28, 0) == 1:
        return "failed"
    return "completed" if agent else "idle"


def _relations(query, panel, root, authorized):
    columns, _, raw, _, meta, ann = root
    if query.access.binding != "projects" or not raw:
        return
    if not {"parent_conversation_id", "title"} <= columns:
        panel.incomplete = True
        return
    side_ids = {value for value in map(bytes.decode, repeated(ann, 17, 2)) if canonical(value)}
    titles = {}
    for entry in repeated(ann, 18, 2):
        key = _text(entry, 1)
        if key in side_ids:
            titles[key] = _label(_text(entry, 2))
    origin = _text(raw, 24)
    if not canonical(origin):
        origin = ""
    sid = panel.sid
    question = field(raw, 22, 0) == SIDE_QUESTION
    ids = sorted(side_ids)[:256]
    if len(ids) < len(side_ids):
        panel.incomplete = True
    # field 24 is the native fork origin. Prefilter its encoded UUID in SQL
    # and parse it below; a title mentioning the same ID is never sufficient.
    marks = ",".join("?" for _ in [origin, *ids])
    with query.index.db(query.index.source/"conversation_summaries.db") as conn:
        sql = """SELECT conversation_id, parent_conversation_id, nesting_depth, source, status,
                not_fully_idle, CASE WHEN length(title)<=512 THEN title END, raw_summary
            FROM conversation_summaries AS c
            WHERE conversation_id<>? AND coalesce(killed,0)=0 AND """+indexed_project(conn)+"""=?
            AND typeof(raw_summary)='blob' AND length(raw_summary) BETWEEN 1 AND 1048576
            AND (parent_conversation_id=? OR conversation_id IN ("""+marks+""")
                 OR (nesting_depth=0 AND coalesce(source,'')=''
                     AND (instr(raw_summary,?)>0 OR instr(raw_summary,?)>0)))
            AND (SELECT count(*) FROM conversation_summaries WHERE conversation_id=c.conversation_id)=1
            ORDER BY nesting_depth, conversation_id LIMIT 257"""
        args = (sid, OUTSIDE if panel.project == GENERAL else panel.project,
                sid, origin, *ids, b"\xc2\x01\x24" + sid.encode(),
                b"\x8a\x01\x24" + sid.encode() if question else None)
        remaining = 12 << 20
        for n, (target, parent, depth, source, status, busy, title, child) in enumerate(conn.execute(sql, args)):
            remaining -= len(child)
            if n == 256 or remaining < 0:
                panel.incomplete = True
                break
            if not canonical(target):
                continue
            nested = parent == sid and depth == 1
            independent = not parent and depth == 0 and not source
            if not (nested or independent):
                continue
            try:
                other, annotations = _summary(child, panel.project, sid if nested else target, sid if nested else "")
                if (_text(other, 19) != _text(meta, 19)
                        or independent and _text(other, 6) != target):
                    continue
                typ, src = field(child, 22, 0), field(child, 20, 0)
                if (typ == SIDE_QUESTION and target in side_ids and src in (None, 0, JETBOX)
                        and source in (None, "", "side_question", "SIDE_QUESTION")):
                    kind, fallback = "side", "分支问题"
                    title = titles.get(target) or title
                    side_ids.remove(target)
                elif (nested and src == SUBAGENT and typ != SIDE_QUESTION and target not in side_ids
                      and source in (None, "", "subagent", "SUBAGENT", "CORTEX_TRAJECTORY_SOURCE_SUBAGENT")):
                    kind, fallback = "agent", "子智能体"
                elif independent and typ in (None, 0, 1, 4, 17) and target not in side_ids:
                    if target == origin or question and not origin and sid.encode() in repeated(annotations, 17, 2):
                        kind, fallback = "parent", "来源会话"
                    elif _text(child, 24) == sid:
                        kind, fallback = "fork", "聊天分支"
                    else:
                        continue
                else:
                    continue
                attrs = dict(status=_activity(child, status, busy, kind == "agent"))
            except ValueError:
                # A foreign, archived or ambiguous row is not part of the
                # authorized result and must not change its activity hints.
                continue
            if independent:
                if not authorized(target):
                    continue
                # A standalone /btw record is readable. It does not establish
                # support for follow-up turns. Nested records are display only.
                attrs.update(session_id=target, project=panel.project, can_open=True)
                if kind != "side":
                    attrs["can_send"] = True
            elif os.path.lexists(query.access.general_record(target)):
                continue
            panel.add(kind, target, fallback if panel.redact else _label(title) or fallback, **attrs)
    if side_ids or field(raw, 30, 0) and not any(x["kind"] == "agent" for x in panel.items.values()):
        panel.incomplete = True


def _artifacts(query, panel):
    directory = query.index.source/"brain"/panel.sid
    if not directory.exists():
        return
    if directory.resolve() != directory or not directory.is_dir():
        raise ValueError()
    # Inspect only the bounded, same-conversation metadata. Never read an
    # artifact body or descend into logs, nested conversations, or previews.
    suffix = ".metadata.json"
    with os.scandir(directory) as entries:
        for n, entry in enumerate(entries):
            if n >= 1024:
                panel.incomplete = True
                break
            if not entry.name.endswith(suffix):
                continue
            name = entry.name[:-len(suffix)]
            if not name or basename(name) != name or name.endswith(suffix):
                continue
            try:
                info = query.artifact_metadata(panel.sid, directory/name)
            except (OSError, ValueError, RecursionError, RuntimeError):
                panel.incomplete = True
                continue
            if info:
                kind = {"ARTIFACT_TYPE_IMPLEMENTATION_PLAN": "实施计划",
                        "ARTIFACT_TYPE_WALKTHROUGH": "完成说明",
                        "ARTIFACT_TYPE_TASK": "任务清单"}.get(info.get("artifactType"))
                panel.add("artifact", name, "产物" if panel.redact else name, **({"detail": kind} if kind else {}))


def _workspace(query, panel, root):
    _, _, raw, uris, meta, _ = root
    if query.access.binding != "projects" or not canonical(panel.project) or not uris:
        return
    workspaces = json.loads(uris)
    if not workspaces:
        return
    if not isinstance(workspaces, list) or len(workspaces) > 128:
        raise ValueError()
    descriptor = project_descriptor(query.access.project_directory()/(panel.project+".json"))
    if descriptor.get("backendType") not in (None, "BACKEND_TYPE_LOCAL"):
        return
    env = _text(meta, 19)
    if env:
        allowed = [environment_uri(descriptor, env)]
    else:
        allowed = [folder["gitFolder"]["folderUri"] for folder in descriptor["projectResources"]["resources"]
                   if "gitFolder" in folder]
    records = repeated(raw, 9, 2) or repeated(meta, 1, 2)
    for uri in workspaces:
        if not isinstance(uri, str) or uri not in allowed or not uri.startswith("file:///"):
            continue
        path = Path(unquote(urlsplit(uri).path, errors="strict"))
        name = basename(path.name)
        if not name:
            continue
        # The descriptor establishes a workspace relationship, not that the
        # directory still exists or the recorded branch is currently checked out.
        branches = {_text(ws, 4) for ws in records if _text(ws, 1) == uri and _text(ws, 4)}
        panel.add("environment", uri, name)
        if len(branches) == 1:
            branch = _label(branches.pop())
            if branch:
                panel.add("branch", uri, branch, branch=branch, detail=name + " · 会话记录")


_LINK = re.compile(r"""https?://[^\s<>"'\x60\[\]()，。；！？]+""")
_PR = re.compile(r"/([A-Za-z0-9-]+)/([A-Za-z0-9_.-]+)/pull/([1-9][0-9]{0,15})/?")


def _link(panel, url, detail):
    # No access-bearing query, fragment, userinfo or local file handoff.
    if not url or not url.isascii() or len(url) > 2048 or not readable(url) or re.search(r"[\\?#@%\s]", url):
        return
    parsed = urlsplit(url)
    host = parsed.hostname
    if (parsed.scheme not in ("http", "https") or not host or not re.fullmatch(r"[a-z0-9.-]+", host)
            or not re.fullmatch(r"[A-Za-z0-9.-]+(?::[0-9]+)?", parsed.netloc)
            or parsed.port == 0 or ".." in parsed.path.split("/")):
        return
    pr = _PR.fullmatch(parsed.path) if host == "github.com" and not parsed.port else None
    if pr:
        repo = pr[1] + "/" + pr[2]
        panel.add("pr", repo.lower() + "/" + pr[3], repo + " #" + pr[3],
                  url=url, status="mentioned")
    else:
        panel.add("source", url, _label(host + parsed.path) or host, url=url, detail=detail)


def _step(panel, kind, status, payload, task, metadata):
    if (field(payload, 1, 0) not in (None, kind) or field(payload, 4, 0) not in (None, status)
            or field(metadata, 37, 2) is not None):
        raise ValueError()
    # Desktop stores TaskDetails separately. Older records may include it
    # in the Step envelope. A normal run_command alone is not a background task.
    embedded = field(payload, 148, 2)
    if task and embedded and task != embedded:
        raise ValueError()
    task = task or embedded
    call = field(metadata, 4, 2) or b""
    tool = _text(call, 2)
    if task and kind != 127 and tool not in ("invoke_subagent", "spawn_subagent"):
        key = _label(_text(task, 1))
        if key:
            title = "" if panel.redact else _label(_text(task, 7))
            panel.add("task", key, title or "后台任务",
                      status=STEP_STATUS.get(status, "unknown"))
    if status != 3 or panel.redact:
        return
    if kind == 15:  # PlannerResponse.response/modified_response, never thinking.
        for match in _LINK.finditer(visible(payload)):
            _link(panel, match.group().rstrip(".,:;!"), "对话中提及")
    elif kind == 31:
        result = field(payload, 40, 2) or b""
        if not field(result, 5, 0):
            _link(panel, _text(result, 3) or _text(result, 1), "已读取")
    elif kind == 33:
        for document in repeated(field(payload, 42, 2) or b"", 2, 2):
            _link(panel, _text(document, 3), "搜索结果")
    elif kind == 8:
        view = field(payload, 14, 2) or b""
        if field(view, 17, 0) == 1:
            name = _label(_text(field(view, 18, 2) or b"", 1))
            if name:
                panel.add("skill", name, name)
    elif kind == 132 and tool == "read_url_content":
        args = json.loads(_text(call, 3), object_pairs_hook=unique_fields)
        if isinstance(args, dict):
            _link(panel, _label(args.get("Url"), 2048), "已读取")


def _steps(index, panel, count):
    if not count:
        return
    trace = index.source/"conversations"/(panel.sid+".db")
    if trace.resolve() != trace:
        raise ValueError()
    with index.db(trace) as conn:
        conn.execute("BEGIN")
        if conn.execute("SELECT max(idx) FROM steps").fetchone()[0] != count - 1:
            raise ValueError()
        remaining = 12 << 20
        columns = {r[1] for r in conn.execute("PRAGMA table_info(steps)")}
        details = "length(task_details)>0" if "task_details" in columns else "0"
        task = "CASE WHEN length(task_details)<=65536 THEN task_details END" if "task_details" in columns else "NULL"
        meta = "CASE WHEN length(metadata)<=65536 THEN metadata END" if "metadata" in columns else "NULL"
        rows = conn.execute(f"""SELECT step_type, status,
                CASE WHEN length(step_payload)<=1048576 THEN step_payload END, {task}, {meta}
            FROM steps WHERE idx>=0 AND idx<? AND (step_type IN (8,15,21,31,33,112,132) OR {details})
            ORDER BY idx DESC LIMIT 513""", (count,))
        for n, (kind, status, payload, task, metadata) in enumerate(rows):
            if n == 512 or len(panel.items) >= 256:
                panel.incomplete = True
                break
            if (payload is None and not task or
                    any(value is not None and not isinstance(value, bytes) for value in (payload, task, metadata))):
                panel.incomplete = True
                continue
            remaining -= len(payload or b"") + len(task or b"") + len(metadata or b"")
            if remaining < 0:
                panel.incomplete = True
                break
            try:
                _step(panel, kind, status, payload or b"", task, metadata or b"")
            except (ValueError, RecursionError):
                panel.incomplete = True


def read_panel(query, body, private, authorized):
    sid, project = body.get("session_id"), body.get("project")
    if (set(body) != {"session_id", "project"} or not canonical(sid)
            or not (canonical(project) or project == GENERAL) or not private() or not authorized(sid)):
        return None
    access = query.access
    owner = access.owner_id()
    scope = access.scope()
    panel = _Panel(sid, project, scope[1])
    root = _root(query.index, panel)
    if not owner or access.binding == "projects" and project not in scope[0]:
        return None
    paths = [query.index.source/"conversation_summaries.db"]
    before = generation(paths)
    try:
        _relations(query, panel, root, authorized)
    except ValueError:
        panel.incomplete = True
    related = panel.items.copy()
    try:
        if not panel.redact:
            _workspace(query, panel, root)
    except (KeyError, OSError, TypeError, ValueError, AttributeError, RecursionError):
        panel.incomplete = True
    try:
        _steps(query.index, panel, root[1])
    except (OSError, ValueError, sqlite3.Error, RuntimeError):
        panel.incomplete = True
    task_count = field(root[2], 29, 0) or 0
    found = sum(x["kind"] == "task" for x in panel.items.values())
    if task_count > found:
        panel.incomplete = True
        if not found:
            panel.add("task", "task-count", "后台任务（共 %d 项）" % task_count, detail="未读取到任务详情")
    try:
        _artifacts(query, panel)
    except (OSError, TypeError, ValueError, RuntimeError):
        panel.incomplete = True
    # Discard all output if authorization or the source snapshot changed
    # while scanning. Never use the polling cache or invoke native RPCs.
    if not private() or not authorized(sid) or _root(query.index, panel) != root:
        raise ValueError()
    if not before or before != generation(paths):
        # An unrelated chat can also change the WAL. Recheck just these
        # relationships, including nested entries which are not chat targets.
        fresh = _Panel(sid, project, panel.redact)
        _relations(query, fresh, root, authorized)
        if fresh.items != related:
            raise ValueError()
    if (any(not authorized(x["session_id"]) for x in related.values() if x.get("can_open"))
            or not private() or access.owner_id() != owner or access.scope() != scope):
        raise ValueError()
    return {"panel": dict(session_id=sid, project=project, items=list(panel.items.values()),
                          incomplete=panel.incomplete)}
