"""Local read-only observations. Keep only bounded excerpts of public tool events."""
from collections import OrderedDict
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import threading
import time

from bridge_ipc import readable, unique_fields
from link_platform import connect_local, open_snapshot

MAX_STEPS = 96
MAX_COMMAND = 1024
MAX_OUTPUT = 4096
MAX_DETAIL = 24576
MAX_LINE = 4 << 20
MAX_NUMBER = (1 << 53) - 1
TOOLS = {
    "read_file": "read", "view_file": "read",
    "write_file": "write", "write_to_file": "write",
    "edit_file": "edit", "replace_file_content": "edit",
    "multi_replace_file_content": "edit",
    "find_by_name": "search", "grep_search": "search", "search_files": "search",
    "list_dir": "search", "list_directory": "search", "search_dir": "search",
    "list_files": "search", "search_text": "search", "codebase_search": "search",
    "run_command": "command", "command_status": "command",
    "search_web": "web", "web_search": "web", "read_url_content": "web",
    "view_content_chunk": "web", "browser_subagent": "web",
    "spawn_subagent": "agent", "invoke_subagent": "agent", "send_message": "agent",
}
# The Go adapter only receives a basename. Exclude hidden components and
# explicit credential files here, before dropping the parent directories.
PRIVATE_FILE = re.compile(
    r"^(?:auth|env|cookies?|tokens?)\.(?:json|txt|ya?ml|toml|ini|conf)(?:$|\.)|"
    r"^(?:secrets?|passwords?|passwd|credentials?|keystore|"
    r"(?:api|access|private|session)[-_ ]?key|id_(?:rsa|ed25519|ecdsa|dsa))(?:$|\.)|"
    r"\.(?:pem|p12|pfx|key|crt|der|cer|jks|kdbx|sqlite3?|db)(?:$|[.-])", re.I)
STATUS = {"DONE": "completed", "ERROR": "failed", "FAILED": "failed",
          "CANCELLED": "cancelled", "CANCELED": "cancelled", "RUNNING": "running"}


def number(v):
    return type(v) is int and 0 <= v <= MAX_NUMBER


def basename(path):
    if not path or any(p.startswith(".") or PRIVATE_FILE.search(p) for p in Path(path).parts):
        return ""
    name = Path(path).name
    if re.fullmatch(r"[\w][\w .()+-]{0,119}", name) and name.strip() == name:
        return name
    return ""


# Project only explicit public fields. The Go adapter applies the display
# policy to these samples before they may be sent to a phone.
SOURCE_SUFFIXES = {".txt",".md",".go",".rs",".js",".ts",".tsx",".jsx",".py",".java",".swift",
                   ".kt",".c",".cc",".cpp",".h",".hpp",".rb",".html",".css",".vue",".mjs"}


def public_command(line):
    if not isinstance(line, str) or len(line) > 8192:
        return
    if line.startswith('"'):
        try:
            line = json.loads(line)
        except ValueError:
            return
    if (isinstance(line, str) and 0 < len(line) <= MAX_COMMAND and line.strip()
            and readable(line) and len(line.encode()) <= MAX_COMMAND):
        return line


def may_show(step):
    if step["tool"]=="command":
        return bool(step.get("command"))
    name = step.get("summary","")
    return (step["tool"]=="read" and name and basename(name)==name
            and Path(name).suffix.lower() in SOURCE_SUFFIXES)


def excerpt(value):
    if not isinstance(value, str) or len(value) > MAX_LINE:
        return {}
    value = value.replace("\r\n", "\n")
    if not readable(value.replace("\n", "").replace("\t", "")):
        return {}
    raw=value.encode()
    short=raw[:MAX_OUTPUT].decode("utf-8","ignore")
    if not short.strip():
        return {}
    result=dict(output=short)
    if len(raw)>MAX_OUTPUT:
        result["truncated"]=True
    return result


def detail_size(row):
    # Match Go's JSON encoder including field names, escaping and separators.
    fields = {k:row[k] for k in ("command","output","truncated") if row.get(k)}
    if not fields:
        return 0
    raw = json.dumps(fields, ensure_ascii=False, separators=(",",":"))
    return len(raw.encode())-1+5*sum(raw.count(c) for c in "<>&")


def bounded(values):
    budget = MAX_DETAIL
    for row in reversed(values):
        if detail_size(row) > budget:
            row.pop("output",None)
            row.pop("truncated",None)
        if detail_size(row) > budget:
            row.pop("command",None)
        budget -= detail_size(row)
    return values


def tool_fields(call):
    """Transcript args can contain JSON-encoded literals. Never interpret commands."""
    if not isinstance(call, dict) or not isinstance(call.get("name"), str) or not call["name"]:
        return
    tool = TOOLS.get(call["name"], "other")
    path = ""
    args = call.get("args")
    if tool in ("read", "write", "edit") and isinstance(args, dict):
        value = args.get("Path", args.get("TargetFile"))
        if isinstance(value, str) and len(value) <= 8192:
            if value.startswith('"'):
                try:
                    value = json.loads(value)
                except ValueError:
                    value = None
            if (isinstance(value, str) and value.startswith("/") and not value.startswith("//")
                    and readable(value) and len(value.encode()) <= 4096 and str(Path(value)) == value
                    and ".." not in Path(value).parts):
                path = value
    result = dict(type="tool", tool=tool)
    if call["name"]=="run_command" and isinstance(args,dict):
        command=public_command(args.get("CommandLine"))
        if command:
            result["command"]=command
    name = basename(path)
    if name:
        result["summary"] = name
    return result, path if tool in ("write", "edit") else ""


def public_summary(row):
    # Never derive a summary from "thinking" or any other model trace.
    text = row.get("public_thinking_summary")
    if not isinstance(text, str) or not text.strip() or not readable(text):
        return
    return text.strip().encode()[:480].decode("utf-8", "ignore").rstrip()


def usage(row):
    counters = [row.get(k) for k in ("input_tokens", "cache_read_tokens", "output_tokens")]
    if not all(number(n) for n in counters) or not 0 < sum(counters) <= MAX_NUMBER:
        return
    result = dict(used_tokens=sum(counters))
    limit = row.get("limit_tokens")
    if number(limit) and limit > 0:
        result["limit_tokens"] = limit
    return result


def signature(path):
    try:
        st = path.lstat()
    except FileNotFoundError:
        return
    if not stat.S_ISREG(st.st_mode):
        raise ValueError()
    return st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns


def generation(paths):
    result = []
    for p in paths:
        base = signature(p)
        if base is None or signature(Path(str(p)+"-journal")) is not None:
            return
        result.append((base, signature(Path(str(p)+"-wal"))))
    return tuple(result)


class ReadCache:
    """A bounded stat gate for polling only. Mutations always take fresh snapshots."""
    def __init__(self):
        self.lock = threading.Lock()
        self.cache = OrderedDict()

    def read(self, paths, key, fetch, cacheable):
        before = generation(paths)
        if before:
            with self.lock:
                entry = self.cache.get(key)
                if entry and entry[0] == before:
                    self.cache.move_to_end(key)
                    return entry[1]
        value = fetch()
        if before and cacheable(value) and before == generation(paths):
            with self.lock:
                self.cache[key] = before, value
                self.cache.move_to_end(key)
                if len(self.cache) > 96:
                    self.cache.popitem(last=False)
        return value


def notify(path, data):
    """Do not send an output unless the worker matched an authorized pre-event."""
    try:
        sid, idx = data["conversationId"], data["stepIdx"]
        call, event = data["toolCall"], data["hookEventName"]
        if (not isinstance(sid, str) or data.get("rootConversationId") != sid or not number(idx)
                or not isinstance(call.get("id"), str) or not 0 < len(call["id"]) <= 1024):
            return
        fields, _ = tool_fields(call)
        identity = json.dumps([call["id"], call["name"], call.get("args")],sort_keys=True).encode()
        digest = hashlib.sha256(identity).hexdigest()
        body = dict(session_id=sid, index=idx, key=digest)
        if event == "PreToolUse":
            body.update(status="running", tool=fields["tool"], summary=fields.get("summary", ""))
            if fields.get("command"):
                body["command"]=fields["command"]
        elif event == "PostToolUse":
            body["status"] = "failed" if data.get("error") else "completed"
        else:
            return
        def submit(info):
            line=json.dumps(dict(op="hook.observe",body=info),ensure_ascii=False).encode()+b"\n"
            with connect_local(path,.025) as peer:
                peer.sendall(line)
                with peer.makefile("rb") as stream:
                    return json.loads(stream.readline(256))
        ack=submit(body)
        if (body["status"]=="completed" and may_show(fields)
                and ack=={"ok":True,"data":{"detail":True}}):
            detail=excerpt(data.get("result"))
            if detail:
                submit(dict(body,status="detail",**detail))
    except Exception:
        # An unavailable observer must never change a permission or tool result.
        return


class Transcript:
    """One append-only JSONL reader. Keep only the latest turn, never entire rows."""
    def __init__(self):
        self.file = self.turn = self.tokens = None
        self.offset = 0
        self.anchor = b""
        self.last = -1
        self.steps = OrderedDict()
        self.pending = {}
        self.paths = set()
        self.incomplete = False

    def ingest(self, row, anchor):
        idx, kind = row.get("step_index"), row.get("type")
        if not number(idx) or idx <= self.last or idx >= 1 << 31:
            return
        self.last = idx
        if kind == "USER_INPUT":
            # Only the independently verified SQLite execution anchor can
            # make an injected SDK user message part of the active turn.
            if row.get("source") == "SYSTEM_SDK" and self.turn == anchor:
                return
            self.turn = str(idx)
            self.tokens = None
            self.steps.clear()
            self.pending.clear()
            self.paths.clear()
            self.incomplete = False
            return
        if self.turn is None:
            return
        status = STATUS.get(row.get("status"))
        if kind == "PLANNER_RESPONSE":
            self.tokens = usage(row) if status == "completed" else None
            summary = public_summary(row)
            if summary and status:
                self.steps[idx] = dict(type="summary", summary=summary, status=status)
            calls = row.get("tool_calls") or []
            self.pending.clear()
            if isinstance(calls, list) and len(calls) <= 512:
                # Desktop emits one consecutive GENERIC per planner tool call.
                # Don't mark a call complete until its own result is observed.
                for i, call in enumerate(calls, idx+1):
                    fields = tool_fields(call)
                    if fields:
                        if row.get("truncated_fields"):
                            fields[0].pop("command",None)
                        self.pending[i] = fields
            else:
                self.incomplete = True
        elif kind == "GENERIC":
            proposed = self.pending.pop(idx, None)
            if not proposed or not status:
                self.incomplete = True
                return
            fields, path = proposed
            if row.get("error"):
                status = "failed"
            self.steps[idx] = dict(fields, status=status)
            if status=="completed" and not row.get("truncated_fields") and may_show(fields):
                self.steps[idx].update(excerpt(row.get("content")))
            if fields["tool"] in ("write", "edit") and status == "completed":
                if path and len(self.paths) < 512:
                    self.paths.add(path)
                else:
                    self.incomplete = True
        elif kind == "CHECKPOINT":
            self.tokens = None
        if len(self.steps) > MAX_STEPS:
            self.steps.popitem(last=False)

    def update(self, path, anchor):
        if path is None:
            self.__init__()
            return
        sig = signature(path)
        if not sig:
            self.__init__()
            return
        if sig == self.file:
            return
        with open_snapshot(path) as stream:
            st = os.fstat(stream.fileno())
            if (st.st_dev, st.st_ino) != sig[:2] or st.st_nlink != 1:
                raise ValueError()
            stream.seek(max(0, self.offset - len(self.anchor)))
            if (self.file is None or sig[:2] != self.file[:2] or sig[2] <= self.file[2]
                    or stream.read(len(self.anchor)) != self.anchor):
                self.__init__()
            stream.seek(self.offset)
            while stream.tell() < sig[2]:
                size = min(MAX_LINE + 1, sig[2] - stream.tell())
                line = stream.readline(size)
                if not line:
                    raise ValueError()
                large = len(line) > MAX_LINE
                if large:
                    while not line.endswith(b"\n") and stream.tell() < sig[2]:
                        line = stream.readline(min(MAX_LINE, sig[2] - stream.tell()))
                        if not line:
                            raise ValueError()
                if not line.endswith(b"\n"):
                    break  # Writer hasn't committed this record yet.
                self.offset = stream.tell()
                if large:
                    self.incomplete, self.tokens = True, None
                    continue
                try:
                    self.ingest(json.loads(line, object_pairs_hook=unique_fields), anchor)
                except (ValueError, TypeError, AttributeError, RecursionError):
                    self.incomplete, self.tokens = True, None
            stream.seek(max(0, self.offset - 128))
            self.anchor = stream.read(min(self.offset, 128))
            self.file = sig


class Observations:
    def __init__(self):
        self.lock = threading.Lock()
        self.live = OrderedDict()
        self.transcripts = OrderedDict()

    def observe(self, body):
        sid, idx, key, status = (body.get(k) for k in ("session_id", "index", "key", "status"))
        if (not isinstance(key, str) or not re.fullmatch("[0-9a-f]{64}", key)
                or not number(idx) or not 0 < idx < 1 << 31):
            return
        now = time.monotonic_ns()
        with self.lock:
            current = self.live.get((sid, key))
            if status == "running":
                tool, summary = body.get("tool"), body.get("summary")
                if (current or tool not in TOOLS.values() and tool != "other"
                        or not isinstance(summary, str) or summary != basename(summary)
                        or summary and tool not in ("read", "write", "edit")):
                    return
                step = dict(type="tool", tool=tool, status=status)
                if summary:
                    step["summary"] = summary
                if tool=="command" and body.get("command"):
                    line=public_command(body["command"])
                    if line:
                        step["command"]=line
                self.live[sid, key] = idx, now, step
                if len(self.live) > 512:
                    self.live.popitem(last=False)
            elif (current and status in ("completed", "failed") and current[0] == idx
                    and current[2]["status"] == "running"):
                current[2].update(status=status, duration_ms=(now - current[1]) // 1000000)
                if status=="completed" and may_show(current[2]):
                    return {"detail":True}
            elif (current and status=="detail" and current[0]==idx
                    and current[2]["status"]=="completed" and may_show(current[2])
                    and "output" not in current[2]):
                detail=excerpt(body.get("output"))
                if detail:
                    if body.get("truncated") is True:
                        detail["truncated"]=True
                    current[2].update(detail)

    def read(self, sid, turn, state, path):
        with self.lock:
            if sid not in self.transcripts:
                self.transcripts[sid] = Transcript()
                if len(self.transcripts) > 32:
                    self.transcripts.popitem(last=False)
            self.transcripts.move_to_end(sid)
            log = self.transcripts[sid]
            try:
                log.update(path, turn)
            except Exception:
                del self.transcripts[sid]
                raise
            matched = log.turn == turn
            combined = dict(log.steps) if matched else {}
            for key, (idx, _, step) in list(self.live.items()):
                if key[0] != sid:
                    continue
                if turn == "idle" or idx <= int(turn):
                    self.live.pop(key, None)
                    continue
                old = combined.get(idx)
                if old and old.get("tool") != step["tool"]:
                    continue
                if old and old["status"] != "running":
                    if old["status"] == step["status"] and "duration_ms" in step:
                        merged = dict(old, duration_ms=step["duration_ms"])
                        if (step.get("output") and not old.get("output")
                                and step.get("summary")==old.get("summary")
                                and step.get("command")==old.get("command")):
                            merged.update({k:step[k] for k in ("output","truncated") if k in step})
                        combined[idx]=merged
                else:
                    combined[idx] = step.copy()
            values = []
            for idx, step in sorted(combined.items()):
                if step["status"] == "running" and state != "running":
                    if state != "cancelled":
                        continue
                    step = dict(step, status="cancelled")
                values.append(dict(step, session_id=sid, turn_id=turn, sequence=idx+1, step_id="s"+str(idx)))
            paths = sorted(log.paths) if matched and not log.incomplete else None
            return bounded(values[-MAX_STEPS:]), log.tokens if matched else None, paths


def stream_sample(native, sid, turn, state, step, text):
    """Local-only diagnostic. No caller-selected offsets, response text or headers."""
    result = dict(state=state, turn=turn, step=step, sqlite_chars=len(text))
    if step < 0 or turn == "idle":
        return result
    start = time.monotonic_ns()
    reply = native("GetCascadeTrajectorySteps", dict(
        cascadeId=sid, stepOffset=step, disableRehydration=True))
    result["rpc_us"] = (time.monotonic_ns() - start) // 1000
    if not isinstance(reply, dict) or not reply.get("steps"):
        return result
    first = reply["steps"][0]
    planner = first.get("plannerResponse")
    if not isinstance(planner, dict):
        return result
    # Only report lengths of recognized visible response fields. Compare the
    # same step and prefix without exporting content, even to the local tool.
    result["lengths"] = {}
    for name in ("response", "modifiedResponse", "content", "text", "originalResponse", "responseText"):
        value = planner.get(name)
        if isinstance(value, str):
            result["lengths"][name] = dict(chars=len(value), aligned=value.startswith(text) or text.startswith(value))
    result["limit_field"] = any(k in obj for obj in (planner, first.get("metadata") or {})
                                for k in ("contextWindow", "contextWindowSize", "limitTokens", "maxContextTokens"))
    return result
