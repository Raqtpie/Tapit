"""AGY Link entry point. Wire the installed scope, host and private bridge."""
import hashlib
import os
from pathlib import Path
import re
import shutil
import sqlite3
import subprocess
import sys
import threading
import time
import uuid

sys.path.insert(0, str(Path(__file__).resolve().parent))
from link_platform import engine_parent, private_state, serve_endpoint

ENGINE_PID = engine_parent()

from agy_wire import MAX_SIZE, field
from bridge_ipc import Operations, REF, TurnHints, UnixServer, retire_turn
from catalog import ModelCatalog, history, transcript_log
from link_rpc import LinkFailure, RPCHandler, failure_code, fetch_catalog, native, resolve_model
from native_approval import NativeApprovals
from native_directory import DirectoryScope
from native_question import NativeQuestions
from presets import Presets
from session_access import GENERAL, OUTSIDE, SessionAccess, atomic, canonical
from session_actions import ManagementOffers, SessionActions, submit_message, valid_text
from session_commands import SessionCommands
from session_index import SessionIndex, db, retry_read, sealed_snapshot, sqlite_busy
from session_model import last_input, turn_input
from session_panel import read_panel
from session_query import SessionQuery
from session_worktree import project_workspace, start_worktree
from submissions import SUBMISSION_TTL, Submissions
from telemetry import Observations, ReadCache, stream_sample
from usage import read_usage

os.umask(0o077)
ROOT = Path(@@ROOT@@)
SID = @@SESSION@@
WRITE_ROOT = @@WRITE_ROOT@@
NATIVE_STOP = @@NATIVE_STOP@@
SOURCE = Path.home() / ".gemini/antigravity"
SOCKET = ROOT / "bridge.sock"
USAGE_SOURCE = str(uuid.uuid4())


def private():
    return private_state(ROOT, ENGINE_PID)


def project_directory():
    return SOURCE.parent/"config"/"projects"


def _access():
    return SessionAccess(ROOT, SID, WRITE_ROOT, NATIVE_STOP, project_directory)


def _index():
    return SessionIndex(SOURCE, db)


def _query():
    return SessionQuery(_index(), _access())


def _actions():
    return SessionActions(
        access=_access(), index=_index(), submissions=submissions, operations=operations,
        offers=offers, private=private, authorized=authorized, current=current,
        native=native, select_model=select_model, send=send,
    )


# Hook and bridge share these entry points and the same live scope checks.
def scope():
    return _access().scope()


def owner_id():
    return _access().owner_id()


def general_record(sid):
    return _access().general_record(sid)


def registered(sid, owner):
    return _access().registered(sid, owner)


def delegation():
    return _access().delegation()


def delegated_root(kind, scope=None):
    return _access().delegated_root(kind, scope)


def command_root():
    return _access().command_root()


def native_command_scope():
    return _access().native_command_scope()


def edit_root():
    return _access().edit_root()


def directory_scope():
    return _access().directory_scope()


def read_scope():
    return _access().read_scope()


def dynamic_directory_enabled(read):
    return _access().dynamic_directory_enabled(read)


def dynamic_directory(path, read):
    return _access().dynamic_directory(path, read)


def tree_enabled():
    return _access().tree_enabled()


def delegated_modes():
    return _access().delegated_modes()


def metadata(sid):
    return _index().metadata(sid)


def current(sid):
    return _index().current(sid, metadata)


def pending_summary(sid):
    return _index().pending_summary(sid, private, authorized)


def root_row(sid):
    return _index().root_row(sid)


def supports_annotations():
    return _index().supports_annotations(owner_id)


def prior_input(sid, base, turn):
    return _index().prior_input(sid, base, turn)


def workspace(sid, turn, paths):
    return _query().workspace(sid, turn, paths)


def listing(body):
    return _query().listing(body, _actions().offer_management, waiting_for_input, available_catalog)


def model_settings(sid):
    return _query().model_settings(sid, available_catalog, private, authorized,
                                   metadata, last_input, native)


def send(sid, text, model, base):
    return submit_message(submissions, sid, text, model, base)


def new_session(body, attempted=None):
    return _actions().new_session(body, attempted)


def sweep_submissions(stopped):
    return _actions().sweep_submissions(stopped)


def cancel_turn(sid, turn, tree=False):
    return _actions().cancel_turn(sid, turn, tree)


def manage_session(body):
    return _actions().manage_session(body)


def idle_for_switch(sid):
    return _actions().idle_for_switch(sid)


def authorized(sid, cached=False):
    if SID!="projects":return sid==SID
    if not canonical(sid):return False
    projects,_=scope()
    # A busy index is not proof of a foreign project. If retries fail, the
    # hook must decline and the bridge must leave its active references alone.
    try:project=(read_cached(metadata,sid) if cached else retry_read(metadata,sid))[0]
    except ValueError:return False
    if project in (None, "", OUTSIDE):
        if GENERAL not in projects:
            return False
        # Markers identify our own drafts. Desktop-created chats have none.
        if project == OUTSIDE and not os.path.lexists(general_record(sid)):
            return True
        return registered(sid,owner_id())
    return project!=GENERAL and project in projects and not os.path.lexists(general_record(sid))


def available_catalog():
    return fetch_catalog(native)


def select_model(body):
    return resolve_model(native, SOURCE, body)


def maintain_submissions(stopped):
    while not stopped.wait(60):
        sweep_submissions(stopped)


submissions = Submissions(ROOT, atomic, lambda *args: retry_read(prior_input, *args))
submission = submissions.path
offers = ManagementOffers()
session_commands = SessionCommands()
read_cache = ReadCache()
observations = Observations()
hints = TurnHints(ROOT)
operations = Operations()
presets = Presets(field)
native_approvals = NativeApprovals(WRITE_ROOT, field, ROOT, edit_root, native_command_scope, directory_scope, read_scope, dynamic_directory)
native_questions = NativeQuestions(ROOT, field)


def waiting_for_input(sid):
    try:
        raw = pending_summary(sid)
        return bool(raw and len(raw) <= 2**20 and field(raw, 8))
    except (ValueError, IndexError, OSError, sqlite3.Error):
        return False


def read_cached(fn, sid):
    return _index().read_cached(fn, sid, read_cache, current, pending_summary)


def observe_hook(body):
    sid = body.get("session_id")
    if private() and canonical(sid) and (SID == "projects" or SID == sid):
        # PreToolUse has already authorized the session. PostToolUse may
        # finish only a known call. The reader always checks live membership.
        return observations.observe(body) or True
    return True


def telemetry(op, body, sid):
    if not canonical(sid):
        return
    if op == "session.changes.read" and body.get("scope") != "turn":
        return workspace(sid, None, None)
    turn, state, step, text = read_cached(current, sid)
    if op == "diagnostic.sample":
        if set(body) != {"session_id"}:
            return
        return stream_sample(native, sid, turn, state, step, text)
    if turn == "idle" or op != "session.context.read" and body.get("turn_id") != turn:
        return
    steps, tokens, paths = observations.read(sid, turn, state, transcript_log(SOURCE, sid))
    if op == "session.steps.read":
        return dict(timeline=dict(session_id=sid, turn_id=turn, steps=steps))
    if op == "session.context.read":
        return dict(context=dict(session_id=sid, **tokens)) if tokens else None
    if paths is not None:
        return workspace(sid, turn, paths)


def capabilities():
    return dict(_access().capabilities("@@VERSION@@", supports_annotations), usage_source=USAGE_SOURCE)


def read_turn(body, sid, turn, state, step, text):
    approval = None
    changes = body.get("include_changes") is True
    managed = body.get("include_host_lifetime") is True
    terminal = managed and body.get("include_native_command") is True
    scopes = managed and body.get("include_approval_scopes") is True
    if state == "running" and managed and (WRITE_ROOT or changes and edit_root()
            or terminal and native_command_scope() or scopes and
            (directory_scope() or read_scope() or dynamic_directory_enabled(True) or dynamic_directory_enabled(False))):
        approval = native_approvals.read(sid, turn, lambda: read_cached(pending_summary, sid), native)
        if approval:
            details = approval["details"]
            scoped = any(k in details for k in ("session_directory","session_rule","outside_sandbox","persistent_rule"))
            if (scoped and not scopes or details["operation"]=="replace" and not changes
                    or details["operation"]=="command" and not terminal):
                approval = None
    if state == "running" and approval:
        native_questions.discard(sid)
        return {"approval": approval}
    if state == "running" and body.get("include_question") is True:
        question = native_questions.read(sid, turn, lambda: read_cached(pending_summary, sid), native)
        if question:
            return {"question": question}
    offset = body.get("offset", 0)
    reset = (body.get("turn_id") != turn or body.get("step") != step
             or type(offset) != int or offset < 0 or offset > len(text))
    if reset:
        offset = 0
    chunk = text[offset:offset+8192]
    next_pos = offset + len(chunk)
    return {"delta": {"session_id": sid, "turn_id": turn, "step": step,
                      "offset": next_pos, "reset": reset, "text": chunk,
                      "state": state, "final": state != "running" and next_pos == len(text)}}


def _dispatch(req, continued=None):
    if not private():
        raise ValueError()
    op = req["op"]
    body = req.get("body") or {}
    if op == "capabilities":
        return capabilities()
    if op == "usage.read":
        if body != {"usage_source": USAGE_SOURCE}:
            return None
        usage = read_usage(native)
        if usage and private():
            return dict(usage_source=USAGE_SOURCE, usage=usage)
        return None
    if op == "list":
        return listing(body)
    if op == "session.workspace.read":
        return project_workspace(_actions(), body)
    if op in ("start", "start.preset"):
        attempted = []
        try:
            if op == "start.preset" and not body.get("permission"):
                raise LinkFailure("preset_unverified")
            return new_session(body, attempted)
        except Exception as exc:
            if not attempted:
                exc.not_submitted = True
            raise
    sid=body.get("session_id")
    observational = op in ("session.steps.read", "session.context.read", "session.changes.read", "diagnostic.sample")
    if not authorized(sid, cached=op in ("read","history") or observational):
        if isinstance(sid,str):
            native_questions.discard(sid)
            native_approvals.discard(sid)
        if op == "question.answer":
            return {"unavailable": True}
        raise ValueError()
    if observational:
        return telemetry(op, body, sid)
    if op == "session.manage":
        return manage_session(body)
    if op in ("session.commands.read", "session.command"):
        return session_commands.handle(op, body, _actions())
    if op == "model.read":
        return model_settings(sid)
    if op in ("permission.read", "permission.set"):
        if not canonical(sid):
            return None
        def lookup():
            return _index().preset_row(sid, private, authorized)
        value = presets.handle(op, body, lookup, native, delegated_modes, idle_for_switch)
        return {"preset": value} if value else None
    if op == "session.panel.read":
        return read_panel(_query(), body, private, authorized)
    if op=="artifact.check":
        return _query().artifact_visible(sid, body)
    if op=="history":
        return _query().history_page(sid, body, history, private, authorized, metadata)
    previous = submissions.read(sid)
    try:
        turn, state, step, text = read_cached(current, sid) if op == "read" else retry_read(current, sid)
    except (ValueError, sqlite3.Error, OSError) as exc:
        if sqlite_busy(exc):
            raise
        native_questions.discard(sid)
        native_approvals.discard(sid)
        if op in ("question.answer","decide"):return {"unavailable":True}
        raise
    submissions.retire(sid, previous, turn, state, step)
    if state!="running":
        native_questions.discard(sid)
        native_approvals.discard(sid)
        retire_turn("terminal",native_command_scope(),sid,turn)
        owner=owner_id()
        cleanup=DirectoryScope(ROOT,"",owner,ROOT,True) if owner else None
        retire_turn("directory",directory_scope() or cleanup,sid,turn)
        retire_turn("readonly",read_scope() or cleanup,sid,turn)
    if op=="question.answer":
        if state!="running" or not native_questions.answer(body,turn,lambda:retry_read(pending_summary,sid),native):
            return {"unavailable":True}
        return True
    if op == "read":
        return read_turn(body, sid, turn, state, step, text)
    if op == "send":
        return _actions().send_existing(body, sid, turn, state, step, continued)
    if op == "decide" and body.get("instance_id") == native_approvals.instance:
        if (state != "running" or body.get("turn_id") != turn
                or not native_approvals.decide(body, lambda: retry_read(pending_summary,sid), native)):
            return {"unavailable": True}
        return True
    if op == "decide":
        return {"unavailable": True}
    if body.get("turn_id") != turn:
        return None
    if op == "stop" and state == "running":
        return True if cancel_turn(sid,turn,body.get("all",False)) else None
    if op == "continue" and state == "cancelled" and set(body) == {"session_id","turn_id"}:
        # This asks the agent to resume. It never replays a tool or grants
        # a permission. The normal send path rechecks the live turn.
        return _dispatch({"op": "send", "body": {"session_id": sid,
                          "text": "请继续刚才被中断的任务。请先核对进度，避免重复执行。"}}, continued=turn)
    return None


def dispatch(req):
    op, body = req["op"], req.get("body") or {}
    if op not in ("send", "continue", "stop", "permission.set", "session.manage", "session.command", "start", "start.preset"):
        return _dispatch(req)
    if op in ("start", "start.preset"):
        key = ("start", body.get("project"))
    else:
        # A slow submission must not suppress a targeted stop or a read.
        key = ("stop" if op == "stop" else "turn", body.get("session_id"))
    with operations.enter(key) as acquired:
        if not acquired:
            if op in ("start", "start.preset"):
                return {"not_submitted": True}
            return {"busy": True} if op == "send" else None
        return _dispatch(req)


def steer_binding(sid, turn):
    if (not private() or not canonical(sid) or not isinstance(turn, str)
            or not re.fullmatch(r"0|[1-9][0-9]{0,10}", turn)
            or not authorized(sid)):
        return
    raw = pending_summary(sid)
    if not raw or field(raw, 8):
        return
    trajectory = field(raw, 4, 2)
    if not trajectory or not canonical(trajectory.decode("ascii")):
        return
    if current(sid)[:2] != (turn,"running"):
        return
    with db(SOURCE/"conversations"/(sid+".db")) as conn:
        conn.execute("BEGIN")
        anchor, execution = turn_input(conn)
        tail = conn.execute("SELECT status FROM steps ORDER BY idx DESC LIMIT 1").fetchone()
    if execution and str(anchor) == turn and tail and tail[0] not in (6,9):
        return turn, trajectory, owner_id(), execution


def steer(body, peer):
    deadline = time.monotonic() + 4
    sid, turn, text = body.get("session_id"), body.get("turn_id"), body.get("text")
    declined = {"not_submitted":True}
    if (set(body) != {"session_id","turn_id","text"} or not canonical(sid)
            or not valid_text(text) or text.lstrip().startswith("/")):
        return declined
    with operations.enter(("turn",sid)) as acquired:
        if not acquired:
            return declined
        binding = steer_binding(sid, turn)
        if not binding or not binding[2]:
            return declined
        return hints.wait(peer, sid, binding, text, deadline)


class Bridge(RPCHandler):
    def route(self, req):
        if req.get("op") == "start.worktree":
            return start_worktree(_actions(), req.get("body"), self)
        if req.get("op") == "message.steer":
            return steer(req["body"], self.connection)
        if req.get("op") == "hook.steer":
            if hints.handoff(req["body"], steer_binding, submissions.record, self.wfile, self.rfile):
                return self.HANDLED
            return None
        if req.get("op") == "hook.observe":
            return observe_hook(req["body"])
        if req.get("op") == "hook.wait":
            # Never admit a legacy pre-tool decision, including on reload.
            return None
        return dispatch(req)


def serve():
    if not private() or not shutil.which("agentapi"):
        return
    with serve_endpoint(ROOT, SOCKET, private, UnixServer, Bridge) as server:
        if server is None:
            return
        stopped = threading.Event()
        threading.Thread(target=maintain_submissions, args=(stopped,), daemon=True).start()
        try:
            while private():
                server.handle_request()
        finally:
            stopped.set()


if __name__ == "__main__":
    serve()
