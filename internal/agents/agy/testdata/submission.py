"""Offline AGY submission lifetime, provenance, SQLite contention and bridge errors."""
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import os
from pathlib import Path
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import threading
import time
import uuid
from unittest.mock import patch


def uid():
    return str(uuid.uuid4())


plugin = Path(__file__).resolve().parents[1] / "plugin"
with tempfile.TemporaryDirectory() as tmp:
    home = Path(tmp).resolve()
    root, work, host = home/"tapit/agy", home/"work", home/".gemini/antigravity"
    modules = root/"sidecars/link"
    for folder in (modules, work, host/"conversations"):
        folder.mkdir(parents=True, mode=0o700)
    root.chmod(0o700)
    env = dict(HOME=str(home), PATH="/usr/bin:/bin", TMPDIR=str(home))
    sid, project = uid(), uid()
    for src in plugin.glob("*.py"):
        if src.name == "worker.py":
            code = src.read_text()
            for k, v in dict(ROOT=str(root), SESSION="projects", WRITE_ROOT="", NATIVE_STOP=False).items():
                code = code.replace("@@" + k + "@@", repr(v))
            (modules/src.name).write_text(code)
        else:
            shutil.copyfile(src, (root if src.name == "hook.py" else modules) / src.name)
    sys.path.insert(0, str(modules))
    import worker as w
    w.SOURCE = host
    (root/"enabled").write_text("projects")
    (root/"owner").write_text(uid())
    st = work.stat()
    (root/"scope.json").write_text(json.dumps(dict(
        projects=[dict(id=project, name="fixture", can_create=True)],
        native_command=True, command_root=str(work), command_identity=f"{st.st_dev}:{st.st_ino}",
        outside_sandbox=True, session_approvals=True)))
    index = host/"conversation_summaries.db"
    trace = host/"conversations"/(sid+".db")
    with sqlite3.connect(index) as conn:
        conn.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,
            nesting_depth,killed,step_count,status,last_modified_time,not_fully_idle,raw_summary)""")
        conn.execute("INSERT INTO conversation_summaries VALUES(?,?,'fixture','',0,0,4,'CASCADE_RUN_STATUS_RUNNING',1,1,NULL)",
                     (sid,project))
    with sqlite3.connect(trace) as conn:
        conn.execute("CREATE TABLE steps(idx PRIMARY KEY,step_type,status,step_payload)")
        conn.execute("INSERT INTO steps VALUES(0,14,3,NULL),(1,15,3,NULL),(2,14,3,NULL),(3,15,1,NULL)")

    def outside(text="desktop"):
        data = dict(hookEventName="PreToolUse", conversationId=sid, rootConversationId=sid,
                    lastUserInput=text, cwd=str(work), workspacePaths=[str(work)],stepIdx=8,
                    toolCall=dict(id=uid(),name="run_command",
                                  args=dict(CommandLine="echo fixture",WaitMsBeforeAsync=1000,BypassSandbox=True)))
        # Only exercise the Hook. Nothing invokes the command in the test input.
        result = subprocess.run([sys.executable,"-IB","hook.py"], cwd=root, env=env,
                                input=json.dumps(data).encode(), capture_output=True, timeout=8, check=True)
        return json.loads(result.stdout)

    def read():
        return w.dispatch(dict(op="read",body=dict(session_id=sid)))

    def idle(count):
        with sqlite3.connect(index) as conn:
            conn.execute("UPDATE conversation_summaries SET step_count=?,status='CASCADE_RUN_STATUS_IDLE',not_fully_idle=0", (count,))

    def record(base="0", age=0):
        marker = dict(hash=hashlib.sha256(b"phone").hexdigest(),base=base,at=time.time()-age)
        w.atomic(w.submission(sid), marker)
        return marker

    assert w.authorized(sid) and outside() == {}
    marker = w.submission(sid)
    record(age=w.SUBMISSION_TTL+1)
    assert read()["delta"]["state"] == "running" and marker.exists()
    assert outside("phone") == outside("different") == {}
    # Even a well-formed marker must be read through the private-file check.
    marker.chmod(0o644)
    assert outside() == {}
    marker.chmod(0o600)
    marker.rename(root/"moved")
    marker.symlink_to(root/"moved")
    assert outside() == {}
    marker.unlink()
    (root/"moved").rename(marker)
    # A new desktop input suffices even if there was no intermediate poll.
    with sqlite3.connect(trace) as conn:
        conn.execute("INSERT INTO steps VALUES(4,14,3,NULL),(5,15,1,NULL)")
    with sqlite3.connect(index) as conn:
        conn.execute("UPDATE conversation_summaries SET step_count=6")
    assert outside() == {}
    assert read()["delta"]["state"] == "running" and not marker.exists()
    assert not list(work.iterdir())

    # Only a completed post-send turn may retire a live marker immediately.
    latest = record(base="2")
    assert outside() == {}
    idle(6)
    assert read()["delta"]["state"] == "completed" and not marker.exists()
    record(base="4")
    assert read() and marker.exists()
    record(base="4", age=w.SUBMISSION_TTL+1)
    assert read() and not marker.exists()
    fresh = record(base="4")
    w.submissions.retire(sid, latest, "4", "completed", 5)
    assert w.submissions.read(sid) == fresh  # A stale poll cannot erase its replacement.
    marker.unlink()

    # Sweep without another client request. Immature markers and unresolved
    # continuation guards must survive until the source turn advances.
    record(base="4", age=w.SUBMISSION_TTL+1)
    w.atomic(root/("resume-"+sid), "0")
    w.sweep_submissions(threading.Event())
    assert not marker.exists() and not (root/("resume-"+sid)).exists()
    record(base="4")
    w.sweep_submissions(threading.Event())
    assert marker.exists()
    marker.unlink()

    # Real lock, including the no-journal interval after BEGIN EXCLUSIVE.
    # The index must not be opened as immutable while the writer owns it.
    lock = sqlite3.connect(index, check_same_thread=False)
    try:
        lock.execute("BEGIN EXCLUSIVE")
        with ThreadPoolExecutor(max_workers=1) as pool:
            ready = threading.Event()
            original = w.metadata
            attempts = []
            def observed(who):
                attempts.append(who)
                # macOS system SQLite can exceed its requested .3s timeout.
                # Release on the actual retry instead of sleeping .37s.
                if len(attempts) == 2:
                    ready.set()
                return original(who)
            with patch.object(w, "metadata", observed):
                task = pool.submit(w.authorized, sid)
                retried = ready.wait(4)
                lock.rollback()
                assert retried
                assert task.result(timeout=4) and len(attempts) >= 2
        lock.execute("BEGIN EXCLUSIVE")
        assert outside() == {}
    finally:
        lock.rollback()
        lock.close()
    assert w.authorized(sid)

    # A failed snapshot leaves both caches exactly as they were, including
    # answer/decision preflight. A real withdrawal still clears both.
    approval, question = object(), object()
    w.native_approvals.cards[sid] = approval
    w.native_questions.cards[sid] = question
    for target in ("current","metadata"):
        with patch.object(w, target, side_effect=sqlite3.OperationalError("database is locked")), \
                patch.object(w.time,"sleep"):
            for op in ("read","decide","question.answer"):
                try:
                    w.dispatch(dict(op=op,body=dict(session_id=sid)))
                except sqlite3.OperationalError as exc:
                    assert w.failure_code(exc) == "index_busy"
                else:
                    raise AssertionError("locked snapshot became an authoritative result")
                assert w.native_approvals.cards[sid] is approval
                assert w.native_questions.cards[sid] is question
    assert read()["delta"]["state"] == "completed"
    assert sid not in w.native_approvals.cards and sid not in w.native_questions.cards

    def request(body):
        with socket.socket(socket.AF_UNIX) as peer:
            peer.settimeout(5)
            peer.connect(str(w.SOCKET))
            peer.sendall(json.dumps(dict(op="start", body=body)).encode()+b"\n")
            with peer.makefile("rb") as stream:
                return json.loads(stream.readline())

    with w.UnixServer(w.SOCKET,w.Bridge) as server:
        runner = threading.Thread(target=server.serve_forever,kwargs=dict(poll_interval=.02),daemon=True)
        runner.start()
        try:
            unsent = {"ok":False, "data":{"not_submitted":True}}
            assert request({}) == dict(unsent, error="project_unavailable")
            assert request(dict(project=project,agent="agy",text="")) == dict(unsent, error="invalid_text")
            for exc, code in ((TimeoutError("private"), "host_timeout"),
                              (subprocess.TimeoutExpired(["private"],12), "send_timeout"),
                              (sqlite3.OperationalError("database table is locked: private"),"index_busy"),
                              (sqlite3.DatabaseError("private"),"index_unavailable"),
                              (RuntimeError("private"),"internal_error")):
                with patch.object(w, "dispatch", side_effect=exc):
                    assert request({}) == {"ok":False,"error":code}
        finally:
            server.shutdown()
            runner.join(2)
    print("PASS scoped submission expiry, outside provenance, SQLite locks, retained cards and bounded errors")
