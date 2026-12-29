"""Whitelist only user-visible transcript fields and supported send-message variants."""
import json
import os
import re
import stat
import time
import sqlite3
from pathlib import Path
from agy_wire import (visible as planner_text, MAX_SIZE, INPUT_PAGE_LIMIT, INPUT_STEP_LIMIT,
                      input_images, viewed_images)
from collections import Counter
from functools import lru_cache
from link_platform import open_snapshot
from telemetry import ReadCache
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from bridge_ipc import readable


def model_id(value):
    # agentapi treats these tier names as routing requests, not model IDs.
    return (isinstance(value, str) and value.lower() not in ("pro", "flash", "flash_lite")
            and re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]{0,95}", value))


def model_enum(row):
    ref = row.get("modelOrAlias") if isinstance(row, dict) else None
    value = ref.get("model") if isinstance(ref, dict) and set(ref) == {"model"} else None
    if (isinstance(value, str) and re.fullmatch(r"[A-Za-z][A-Za-z0-9_]{0,159}", value)
            and not value.endswith(("_UNSPECIFIED", "_UNKNOWN"))):
        return value


def _label(value, fallback):
    if (isinstance(value, str) and value.strip() and readable(value) and len(value.encode()) <= 160):
        return value.strip()
    return fallback


def _suffix(value):
    if isinstance(value, str) and re.fullmatch(r"-?[a-z][a-z0-9_]{0,23}", value):
        return value.lstrip("-")


class ModelCatalog:
    """One local CascadeModelConfigData snapshot. No account or quota fields leave it."""
    def __init__(self, config):
        if not isinstance(config, dict) or config.get("errorMessage"):
            raise ValueError("model catalog unavailable")
        rows, groups = config.get("clientModelConfigs"), config.get("groupedModels", {})
        if not isinstance(rows, list) or not isinstance(groups, dict):
            raise ValueError("invalid model catalog")
        ids = Counter(row["modelId"] for row in rows if isinstance(row, dict) and model_id(row.get("modelId")))
        available = {}
        for row in rows:
            if not isinstance(row, dict) or row.get("disabled", False) is not False:
                continue
            full, enum = row.get("modelId"), model_enum(row)
            if model_id(full) and ids[full] == 1 and enum:
                available[full] = (enum, _label(row.get("label"), full))
        self.models = []
        self.choices = {}
        self.defaults = {}
        self.enum_counts = Counter(enum for enum, _ in available.values())
        self.preferred = model_enum(config.get("defaultOverrideModelConfig"))
        if self.enum_counts[self.preferred] != 1:
            self.preferred = None
        members = set()
        for base, group in groups.items():
            if not model_id(base) or not isinstance(group, dict):
                continue
            levels = group.get("supportedThinkingLevels", [])
            if not isinstance(levels, list) or not levels:
                continue
            options = {}
            for level in levels:
                suffix = _suffix(level.get("thinkingSuffix")) if isinstance(level, dict) else None
                full = base + "-" + suffix if suffix else ""
                if full in available:
                    options[suffix] = full
            if not options:
                continue
            self.models.append(dict(id=base, name=_label(group.get("displayName"), base), efforts=list(options)))
            members.add(base)
            for level, full in options.items():
                members.add(full)
                self.choices[(base, level)] = (full, available[full][0])
            default = _suffix(group.get("defaultThinkingSuffix"))
            if default in options:
                self.defaults[base] = self.choices[(base, default)]
        # A host with no grouping data can still expose an exact enabled ID.
        # Do not invent levels or reinterpret a disabled group's hidden option.
        for full, (enum, label) in available.items():
            if full in members or full.rpartition("-")[0] in groups:
                continue
            self.models.append(dict(id=full, name=label, efforts=[]))
            self.choices[(full, "")] = (full, enum)

    def select(self, body):
        model, effort = body.get("model", ""), body.get("effort", "")
        if not isinstance(model, str) or not isinstance(effort, str):
            raise ValueError("invalid model")
        if (model, effort) in self.choices:
            return self.choices[(model, effort)]
        if not effort:
            if model in self.defaults:
                return self.defaults[model]
            matches = [item for item in self.choices.values()
                       if (model and item[0] == model) or (not model and item[1] == self.preferred)]
            if len(matches) == 1:
                return matches[0]
        raise ValueError("select one enabled model and effort")

    def selection(self, enum):
        """Reverse only an unambiguous enabled variant of this same catalog."""
        if not isinstance(enum, str) or self.enum_counts[enum] != 1:
            return None
        matches = [pair for pair, (_, native) in self.choices.items() if native == enum]
        if len(matches) == 1:
            model, effort = matches[0]
            return dict(model=model, effort=effort)


MIN_MS, MAX_MS = 946684800000, 4102444800000  # [2000, 2100) UTC
EPOCH = datetime(1970, 1, 1, tzinfo=timezone.utc)
ZONED_TIME = re.compile(
    r"([0-9]{4}-[0-9]{2}-[0-9]{2}[Tt ][0-9]{2}:[0-9]{2}:[0-9]{2})"
    r"(?:\.([0-9]{1,9}))?([Zz]|[+-](?:[01][0-9]|2[0-3]):?[0-5][0-9])"
)


def sent_at_ms(value):
    """Only the step's own creation time, never the session or file timestamp."""
    if type(value) in (int, float):
        if MIN_MS // 1000 <= value < MAX_MS // 1000:
            # Avoid rounding a fractional Unix second down by a whole millisecond.
            return int(Decimal(str(value)) * 1000)
        if MIN_MS <= value < MAX_MS:
            return int(value)
        return None
    match = ZONED_TIME.fullmatch(value) if isinstance(value, str) else None
    if not match:
        return None
    stamp, fraction, zone = match.groups()
    # macOS Python 3.9 requires a numeric offset and 3 or 6 fractional digits.
    offset = "+00:00" if zone in ("Z", "z") else zone[:3] + ":" + zone[-2:]
    try:
        at = datetime.fromisoformat(stamp + "." + ((fraction or "") + "000")[:3] + offset)
    except ValueError:
        return None
    ms = (at - EPOCH) // timedelta(milliseconds=1)
    return ms if MIN_MS <= ms < MAX_MS else None


def split_model(actual):
    if not isinstance(actual, str) or not re.fullmatch("[a-zA-Z0-9._-]{1,96}",actual):
        return "", ""
    model, sep, level = actual.rpartition("-")
    if sep and level in ("low","medium","high","xhigh","max"):
        return model,level
    return actual,""


def entry(row, images=False):
    kind, idx, text = row.get("type"),row.get("step_index"),row.get("content")
    if images and kind == "USER_INPUT" and text in (None, ""):
        text = "<USER_REQUEST></USER_REQUEST>"
    if type(idx) is not int or not 0 <= idx < 1 << 53 or not isinstance(text,str):
        return None
    if kind == "USER_INPUT":
        # Never forward the preamble, workspace metadata or the settings suffix.
        begin, sep, rest = text.partition("<USER_REQUEST>")
        text, end, _ = rest.partition("</USER_REQUEST>")
        if not sep and images:
            text = ""  # Native image-only inputs can lack a request wrapper.
        elif not sep or not end:
            return None
        role = "user"
        model, effort = "", ""
    elif kind == "PLANNER_RESPONSE":
        role = "assistant"
        model, effort = split_model(row.get("model"))
    else:
        return None
    text = text.strip()
    if not text and not (images and role == "user"):
        return None
    # A JSON escape may contain an isolated UTF-16 surrogate. Match
    # encoding/json's replacement behavior, without losing the whole page.
    visible = re.sub(r"[\ud800-\udfff]", "\ufffd", text[:8192])
    item = dict(step=idx,role=role,text=visible,model=model,effort=effort,truncated=len(text)>8192)
    if images and role == "user" and (row.get("source") not in (None, "USER_EXPLICIT", "CORTEX_STEP_SOURCE_USER_EXPLICIT")
                                      or row.get("status") not in (None, "DONE", "CORTEX_STEP_STATUS_DONE")):
        if not text:
            return None
        item["_skip_images"] = True
    sent = sent_at_ms(row.get("created_at"))
    if sent is not None:
        item["sent_at_ms"] = sent
    if (role == "assistant" and isinstance(row.get("truncated_fields"), list)
            and "content" in row["truncated_fields"]):
        item["truncated"] = True
    return item


def transcript_log(source, sid):
    root = source/"brain"/sid
    if root.is_symlink():
        raise ValueError()
    # Prefer AGY's main transcript. Never descend into child conversations.
    for path in (root/".system_generated/logs/transcript.jsonl", root/"transcript.jsonl",
                 root/".system_generated/transcript.jsonl", root/"logs/transcript.jsonl"):
        if path.is_file() and path.resolve() == path:
            return path


_HISTORY_BLOCK = 65536
_HISTORY_LINE = 4 << 20


class _Changed(OSError):
    """Retry a short read against a replacement or truncated file."""


def _lines_backwards(stream, end):
    # Freeze the initial length. An appending writer need not stop or
    # cooperate with the reader. A partial JSON line is skipped by the caller.
    parts, size = [], 0
    while end:
        count = min(_HISTORY_BLOCK, end)
        end -= count
        stream.seek(end)
        data = stream.read(count)
        if len(data) != count:
            raise _Changed()
        pieces = data.split(b"\n")
        for i in range(len(pieces)-1, -1, -1):
            part = pieces[i]
            size += len(part)
            if size <= _HISTORY_LINE:
                parts.append(part)
            if i or not end:
                if 0 < size <= _HISTORY_LINE:
                    yield b"".join(reversed(parts))
                parts, size = [], 0


def _weight(item):
    # Include the additional escapes used by Go's JSON encoder.
    return (len(json.dumps(item,ensure_ascii=False).encode())
            + sum(item["text"].count(k)*5 for k in "<>&")
            + sum(item["text"].count(k)*3 for k in "\u2028\u2029"))


def _activity_rows(stream, size, before, process):
    # Scan backwards as before. Generic results follow their planner in call
    # order. Keep only indices and timestamps until the call is confirmed.
    pending = {}
    for line in _lines_backwards(stream, size):
        visible = b"USER_INPUT" in line or b"PLANNER_RESPONSE" in line or b"\\u" in line
        if not visible and not (process and any(x in line for x in (b"GENERIC", b"VIEW_FILE", b"CAPTURE_BROWSER_SCREENSHOT"))):
            continue
        try:
            row = json.loads(line)
        except (ValueError, RecursionError, OverflowError):
            continue
        if not isinstance(row, dict):
            continue
        idx, kind = row.get("step_index"), row.get("type")
        if type(idx) is not int or not 0 <= idx < 1 << 53 or before and idx >= before:
            continue
        if process and kind in ("GENERIC", "VIEW_FILE", "CAPTURE_BROWSER_SCREENSHOT"):
            if row.get("error") or row.get("status") not in ("DONE", "CORTEX_STEP_STATUS_DONE"):
                continue
            if kind == "GENERIC":
                pending[idx] = row.get("created_at")
                if len(pending) > 512:
                    pending.pop(next(iter(pending)))
            else:
                yield row, 8 if kind == "VIEW_FILE" else 63
            continue
        if kind == "PLANNER_RESPONSE" and pending:
            calls = row.get("tool_calls")
            if isinstance(calls, list) and len(calls) <= 512:
                for offset in reversed(range(len(calls))):
                    call, step = calls[offset], idx + offset + 1
                    if (step in pending and isinstance(call, dict) and call.get("name") in
                            ("view_file", "read_file", "view_image", "capture_browser_screenshot", "browser_screenshot", "screenshot", "webview_browser")):
                        yield {"step_index": step, "created_at": pending[step]}, 132
            pending.clear()
        if kind == "USER_INPUT":
            pending.clear()
        yield row, None


def _visible_page(stream, size, before, limit, images=False, process=False):
    items = []
    budget = 100000
    more = False
    candidates = 0
    for row, view in _activity_rows(stream, size, before, process):
        try:
            idx = row["step_index"]
            if items and idx >= items[-1]["step"]:
                continue
            if view:
                item = dict(step=idx, role="assistant", text="", truncated=False, _view=view, intermediate=True)
                sent = sent_at_ms(row.get("created_at"))
                if sent is not None:
                    item["sent_at_ms"] = sent
                    stamp = row.get("created_at")
                    if (isinstance(stamp, str) and "." not in stamp or
                            type(stamp) is int and stamp < MAX_MS // 1000):
                        item["_seconds"] = True
            else:
                item = entry(row, images)
                if process and item and item["role"] == "assistant" and not row.get("error"):
                    calls = row.get("tool_calls")
                    item["process"] = {"kind": "note" if isinstance(calls, list) and calls else "answer",
                                       "after": "s" + str(idx)}
        except (ValueError, RecursionError, OverflowError):
            # Includes an unfinished tail and malformed unrelated tool
            # records. Never let one damaged step discard the other turns.
            continue
        if not item:
            continue
        weight = _weight(item)
        # Do not let ordinary file reads consume the visible message limit.
        # Bound speculative indices independently until their media is verified.
        if len(items) - candidates == limit or candidates >= 128 or weight > budget:
            more = True
            break
        items.append(item)
        if view:
            candidates += 1
        budget -= weight
    return tuple(reversed(items)), more


def _stamp(st):
    if not stat.S_ISREG(st.st_mode) or st.st_nlink != 1:
        raise ValueError()
    return st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns


@lru_cache(maxsize=16)
def _history_snapshot(path, stamp, before, limit, images=False, process=False):
    # Cache only whitelisted, wire-bounded entries, never raw JSONL lines.
    with open_snapshot(path) as stream:
        if _stamp(os.fstat(stream.fileno()))[:2] != stamp[:2]:
            raise _Changed()
        return _visible_page(stream, stamp[2], before, limit, images, process)


_GAP = re.compile(r"\n<truncated ([1-9][0-9]{0,7}) bytes>\n")


def _restored(rows, source, sid, database):
    # The JSONL snapshot can be abbreviated by AGY itself. Only consult a
    # public planner step of the same conversation, with both ends intact.
    if not database or not sid or Path(sid).name != sid:
        return {}
    targets = []
    for item in rows:
        if item["role"] != "assistant" or not item["truncated"]:
            continue
        parts = _GAP.split(item["text"])
        if len(parts) == 3 and parts[0] and parts[2]:
            targets.append((item, *parts))
    if not targets:
        return {}
    path = source/"conversations"/(sid+".db")
    result = {}
    try:
        if path.resolve() != path:
            return {}
        with database(path) as conn:
            conn.execute("BEGIN")
            for item, head, missing, tail in targets:
                row = conn.execute("""SELECT step_payload FROM steps
                    WHERE idx=? AND step_type=15 AND length(step_payload)<=?""",
                    (item["step"], MAX_SIZE)).fetchone()
                if not row or not isinstance(row[0], bytes):
                    continue
                full = planner_text(row[0]).strip()
                if (not full.startswith(head) or not full.endswith(tail)
                        or len(full.encode()) != len(head.encode())+int(missing)+len(tail.encode())):
                    continue
                restored = dict(item, text=full, truncated=False)
                if _weight(restored) <= 100000:
                    result[item["step"]] = restored
    except (OSError, sqlite3.Error, ValueError):
        # Keep the marked transcript; a later read can try again.
        return {}
    return result


_no_images = ReadCache()


def _page_images(items, source, sid, database, generation):
    targets = {entry["step"]: entry for entry in items
               if "_view" in entry or entry["role"] == "user" and not entry.pop("_skip_images", False)}
    if not targets or not database or not sid or Path(sid).name != sid:
        return {}
    path = source/"conversations"/(sid+".db")

    def fetch():
        images = {}
        remaining = INPUT_PAGE_LIMIT
        slots = 128
        scan = 64 << 20
        with database(path) as conn:
            conn.execute("BEGIN")
            # Older indexes may store the step metadata only in the payload.
            meta = "metadata" if any(r[1] == "metadata" for r in conn.execute("PRAGMA table_info(steps)")) else "NULL"
            marks = ",".join("?" for _ in targets)
            rows = conn.execute(f"""SELECT idx, length(step_payload), step_type FROM steps
                WHERE idx IN ({marks}) GROUP BY idx HAVING count(*)=1 AND step_type IN (14,8,63,132)
                AND status=3 AND typeof(step_payload)='blob' AND length(step_payload) BETWEEN 1 AND ?
                AND coalesce(length({meta}),0)<=65536 ORDER BY idx DESC""", (*targets, INPUT_STEP_LIMIT))
            for idx, size, kind in rows:
                if type(idx) is not int or idx not in targets or size > scan or kind != targets[idx].get("_view", 14):
                    continue
                scan -= size
                # Most steps are text-only. Do not copy their private context
                # into Python when the wire payload lacks any image MIME type.
                row = conn.execute(f"""SELECT step_payload, {meta} FROM steps
                    WHERE idx=? AND instr(step_payload, X'696D6167652F')>0""", (idx,)).fetchone()
                if not row:
                    continue
                try:
                    previews = (input_images if kind == 14 else viewed_images)(*row, targets[idx], remaining)
                except (ValueError, TypeError, OverflowError):
                    continue
                if previews:
                    previews = [data for data in previews if data][:slots] or [b""]
                    images[idx] = previews
                    remaining -= sum(map(len, previews))
                    slots -= sum(bool(data) for data in previews)
        return images

    try:
        before = _stamp(path.lstat())
        if path.resolve() != path or before[2] == 0:
            return {}
        # Only cache the absence of images, keyed to the transcript, database
        # and WAL. Never retain attachment data in the history cache.
        key = (path, generation, tuple((idx, e.get("_view")) for idx, e in targets.items()))
        result = _no_images.read((path,), key, fetch, lambda result: not result)
        if result and (path.resolve() != path or _stamp(path.lstat())[:2] != before[:2]):
            return {}
        return result
    except (sqlite3.Error, ValueError, OSError):
        return {}


def history(source, sid, before=0, limit=20, database=None, images=None, process=False):
    if type(before) is not int or before<0 or type(limit) is not int or not 1<=limit<=50:
        raise ValueError()
    for attempt in range(3):
        try:
            path = transcript_log(source, sid)
            if path is None:
                if attempt < 2 and (source/"brain"/sid).is_dir():
                    raise _Changed()
                return dict(session_id=sid,entries=[],more=False)
            stamp = _stamp(path.lstat())
            items, more = _history_snapshot(path, stamp, before, limit, images is not None, process and images is not None)
            # Never cache the database expansion with the log: a busy database
            # may become available without a change to the transcript file.
            restored = _restored(items, source, sid, database)
            if restored:
                page = []
                left = 100000
                for original in reversed(items):
                    item = restored.get(original["step"], original)
                    left -= _weight(item)
                    if left < 0:
                        more = True
                        break
                    page.append(item)
                items = reversed(page)
            entries = [dict(v) for v in items]
            media = _page_images(entries, source, sid, database, stamp) if images is not None else {}
            after = _stamp(path.lstat())
            if (path.resolve() != path or after[:2] != stamp[:2] or after[2] < stamp[2]
                    or after[2] == stamp[2] and after != stamp):
                raise _Changed()
            if images is not None:
                for item in entries:
                    previews = media.get(item["step"], ())
                    item.pop("_seconds", None)
                    if item.pop("_view", None):
                        if previews:
                            item["process"] = {"kind":"view", "viewed":len(previews), "after":"s"+str(item["step"])}
                    elif previews and not any(previews) and not item["text"]:
                        item["text"] = "[Image]"
                    images.extend((item["step"], data) for data in previews if data)
                visible = [e for e in entries if e["text"] or e["step"] in media]
                if not visible and more:
                    # Bound a second pass over unverified empty candidates.
                    # Preserve images on a small page even if the newest
                    # candidate was dropped (e.g. an interrupted upload).
                    earlier = entries[0]["step"]
                    if limit == 50:
                        return history(source, sid, earlier, limit, database)
                    page = history(source, sid, earlier, 50, database, images, process)
                    if len(page["entries"]) > limit:
                        page["entries"] = page["entries"][-limit:]
                        page["more"] = True
                        first = page["entries"][0]["step"]
                        images[:] = [(step, data) for step, data in images if step >= first]
                    return page
                if len(visible) > limit:
                    visible = visible[-limit:]
                    more = True
                    images[:] = [(step, data) for step, data in images if step >= visible[0]["step"]]
                entries = visible
            return dict(session_id=sid,entries=entries,more=more)
        except (FileNotFoundError, _Changed):
            if attempt==2:
                raise
            time.sleep(.01)
