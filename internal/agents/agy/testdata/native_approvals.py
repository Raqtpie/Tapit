"""Offline native AGY contract tests with a synthetic pending summary and host."""
import json
from concurrent.futures import ThreadPoolExecutor
import os
from pathlib import Path
import sqlite3
import sys
import tempfile
import threading
import time
import uuid
from unittest.mock import patch

plugin = Path(__file__).resolve().parents[1] / "plugin"
sid, trajectory = str(uuid.uuid4()), str(uuid.uuid4())


def blob(field, value):
    key = (field << 3) | 2
    tag = bytes([key]) if key < 128 else bytes([(key & 127) | 128, key >> 7])
    size = len(value)
    assert size < 16384
    return tag + (bytes([size]) if size < 128 else bytes([128 | (size&127),size >> 7])) + value


def summary(kind=b"", request=None, name=b"", extra=b"", metadata=b""):
    call = blob(1, b"call") + (blob(2,name) if name else b"")
    msg = (kind + b"\x20\x09" + blob(5, blob(4, call)+metadata)
           + blob(56, blob(21, blob(4,b"test")) if request is None else request) + extra)
    return blob(4, trajectory.encode()) + blob(8, blob(1, msg) + b"\x10\x05")


with tempfile.TemporaryDirectory() as td:
    root = Path(td).resolve()
    code = (plugin / "worker.py").read_text()
    for k, value in dict(SESSION=sid, ROOT=str(root), WRITE_ROOT=str(root), NATIVE_STOP=False).items():
        code = code.replace("@@" + k + "@@", repr(value))
    (root / "worker.py").write_text(code)
    (root / "enabled").write_text(sid)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w
    w.SOURCE=root
    from native_approval import NativeApprovals

    path = root / "sample.txt"
    calls = []
    args = {"Path": str(path), "Content": "only this text"}
    spec = {"resource": {"action": "write_file", "target": str(path)}, "triggerSource":{"type":"TYPE_DEFAULT_FALLBACK"}}
    step = dict(type="CORTEX_STEP_TYPE_GENERIC", status="CORTEX_STEP_STATUS_WAITING",
                metadata={"toolCall": {"id": "call", "name": "write_file"}},
                requestedInteraction={"permission": spec}, generic={"args": args})
    raw = summary()
    w.current = lambda session: ("3", "running", 4, "")
    w.pending_summary = lambda session: raw

    def native(method, params):
        if method == "GetConversationMetadata":
            assert params == {"conversationId": sid}
            return dict(trajectoryId=trajectory, numSteps=6)
        if method == "GetCascadeTrajectorySteps":
            assert params == dict(cascadeId=sid, stepOffset=5, disableRehydration=True)
            return dict(steps=[step])
        assert method == "HandleCascadeUserInteraction"
        calls.append(params)
        if fail:
            raise TimeoutError()
        return {}

    w.native = native

    def read(managed=True):
        return w.dispatch(dict(op="read", body=dict(session_id=sid, offset=0, include_host_lifetime=managed))).get("approval")

    def decide(card, choice="once", **overrides):
        body = {k: card[k] for k in ("session_id", "turn_id", "approval_id", "instance_id", "call_id")}
        body.update(choice=choice, **overrides)
        return w.dispatch(dict(op="decide", body=body))

    stale = {"unavailable": True}
    with patch.dict(spec,triggerSource={"type":"TYPE_FORCE_ASK_HOOK"}):
        assert read() is None
    with patch.dict(step["metadata"],preToolHookResults=[{"decision":"force_ask"}]):
        assert read() is None
    first = read()
    assert first["details"] == dict(operation="create", negative="decline", target_kind="file", target=path.name, content=args["Content"])
    assert read() == first and str(root) not in json.dumps(first)
    assert first["host_managed"] is True and first["expires_at_ms"] == 0
    for failure in (dict(return_value=False), dict(side_effect=TimeoutError()), dict(side_effect=ValueError())):
        for action in (read,lambda:decide(first)):
            with patch.object(w,"native",**failure):
                try:
                    action()
                except OSError:
                    pass
                else:
                    raise AssertionError("transient lookup failure became a decision")
            assert read() == first and not calls
    assert read(False) is None
    with patch("time.time", return_value=time.time()+7*86400), patch("time.monotonic", return_value=float("inf")):
        assert read() == first and read(False) is None
    assert decide(first, "session") == stale and decide(first, persist=True) == stale
    assert decide(first, "directory_session") == stale
    assert decide(first, "always") == stale
    # Desktop 2.43.1 descriptors expose RUN_COMMAND=21 and GENERIC=132.
    # A command may have a dedicated legacy arm (3) or a permission resource
    # (21). No partial overlap is enough to reuse a file approval.
    command = blob(21,blob(1,blob(1,b"command")+blob(2,b"printf x")))
    terminal = blob(28,blob(23,b"printf x")+blob(2,b"/fixture"))
    for incompatible in (
            summary(kind=b"\x08\x15",request=blob(3,b""),name=b"run_command",extra=terminal),
            summary(kind=b"\x08\x15",request=command,name=b"run_command",extra=terminal),
            summary(request=command),summary(request=blob(21,b"\x50\x01")),
            summary(request=blob(21,blob(11,b""))),
            summary(kind=b"\x08\x15"), summary(name=b"run_command"), summary(extra=terminal),
            summary(extra=blob(147,b"")),summary(metadata=blob(29,b"")),
            summary(request=blob(3,b"")+blob(21,b"test")),summary(request=blob(21,b"test")+blob(3,b"")),
            summary(request=blob(21,b"test")+blob(23,b"")),summary(request=blob(21,b"test")+blob(19,b""))):
        with patch.object(w,"pending_summary",return_value=incompatible),patch.object(
                w,"native",side_effect=AssertionError("command must not reach a file decision")):
            assert read() is None
    raw = summary(kind=b"\x08\x84\x01",name=b"write_file",
                  request=blob(21,blob(1,blob(1,b"write_file")+blob(2,str(path).encode()))))
    first = read()
    assert first and not calls
    with patch.object(w,"pending_summary",return_value=summary(
            request=blob(21,blob(1,blob(1,b"write_file")+blob(2,b"/different.txt"))))):
        assert read() is None and decide(first)==stale
    for flags in (dict(), dict(sandboxOverride=True), dict(isDaemon=True), dict(requestedTerminalId="other"),
                  dict(sandboxBypassDisabled=True), dict(proposedCommandLine="different")):
        with patch.dict(step,runCommand=dict(commandLine="printf x",cwd=str(root),**flags)):
            assert read() is None
        with patch.dict(step, type="CORTEX_STEP_TYPE_RUN_COMMAND",
                        metadata=dict(toolCall=dict(id="call",name="run_command")),
                        requestedInteraction=dict(permission=dict(resource=dict(action="command",target="printf x"),
                                                                  approvalScopeFilter=["PERMISSION_SCOPE_ONCE"])),
                        runCommand=dict(commandLine="printf x",cwd=str(root),**flags)):
            assert read() is None
    with patch.dict(spec,resource=dict(action="command",target=str(path))):
        assert read() is None
    with patch.dict(step["metadata"]["toolCall"],originalName="run_command"):
        assert read() is None
    raw = summary()
    first = read()
    assert first and not calls
    for key in ("approval_id", "call_id", "turn_id"):
        assert decide(first, **{key: "late"}) == stale
    with patch.object(w,"pending_summary",side_effect=[raw,raw.replace(b"test",b"edit")]):
        assert decide(first) == stale
    first = read()
    with patch.dict(args, {"Append": "true"}):
        assert read() is None
    with patch.dict(args, {"Content": "different"}):
        assert decide(first) == stale
    with patch.dict(spec, {"onceCoversTask": True}):
        assert read() is None
    with patch.dict(spec, {"approvalScopeFilter": ["PERMISSION_SCOPE_PROJECT"]}):
        assert read() is None
    with patch.dict(spec["resource"], {"target": str(root / "different.md")}):
        assert decide(first) == stale
    with patch.dict(step, {"status": "CORTEX_STEP_STATUS_DONE"}):
        assert read() is None and decide(first) == stale
    raw = None
    assert read() is None and decide(first) == stale
    raw = summary() + summary()
    assert read() is None
    raw = summary()
    path.touch()
    assert read() is None and decide(first) == stale
    path.unlink()
    with patch("time.monotonic", return_value=float("inf")):
        assert decide(first) == stale
        renewed = read()
    assert renewed["approval_id"] != first["approval_id"] and decide(first) == stale
    assert not calls

    for choice, fail in (("once", False), ("deny", False), ("once", True)):
        w.native_approvals = NativeApprovals(str(root), w.field)
        req = read()
        count = len(calls)
        try:
            with patch("time.time",return_value=time.time()+7*86400),patch("time.monotonic",return_value=float("inf")):
                assert decide(req, choice) is True
            assert not fail
        except TimeoutError:
            assert fail
        assert read() is None and decide(req, choice) == stale
        assert len(calls) == count + 1 and calls[-1] == dict(
            cascadeId=sid, interaction=dict(trajectoryId=trajectory, stepIndex=5,
            permission=dict(allow=choice == "once", scope="PERMISSION_SCOPE_ONCE")))
    w.native_approvals = NativeApprovals("", w.field)
    assert read() is None
    # A scoped request goes to the desktop even if the phone isn't connected.
    env = {"__file__": str(root/"testhook.py")}
    exec(compile((plugin/"hook.py").read_text().split("try:\n    print(json.dumps(handle()))")[0],
                 "testhook", "exec"), env)
    import io
    with patch.object(sys,"stdin",io.StringIO(json.dumps(dict(hookEventName="PreToolUse",conversationId=sid,
            rootConversationId=sid, toolCall=dict(id="call",name="write_file",args=args))))):
        assert env["handle"]()=={}
    assert not list(root.glob("wait-*"))

    # Existing files require explicit overwrite semantics and unchanged bytes
    # and identity. No grant can be extended to appends or directory writes.
    fail = False
    path.write_text("original")
    w.native_approvals = NativeApprovals(str(root), w.field, root)
    assert read() is None
    args["Overwrite"] = True
    import io
    with patch.object(sys,"stdin",io.StringIO(json.dumps(dict(hookEventName="PreToolUse",conversationId=sid,
            rootConversationId=sid, toolCall=dict(id="call",name="write_file",args=args))))):
        assert env["handle"]()=={}
    first = read()
    assert first["details"] == dict(operation="overwrite",negative="decline",target_kind="file",target=path.name,content=args["Content"])
    path.write_text("changed")
    assert decide(first) == stale
    second = read()
    assert second != first
    replacement = root/"other.txt"
    replacement.write_text("changed")
    replacement.replace(path)
    assert decide(second) == stale
    for extra in (dict(Append=True), dict(ArtifactMetadata={}), dict(Overwrite=1), dict(Run=True)):
        with patch.dict(args, extra):
            assert read() is None
    card = read()
    before = len(calls)
    gate = threading.Barrier(2)
    def synchronized(method, params):
        result = native(method,params)
        if method == "GetCascadeTrajectorySteps":
            gate.wait(timeout=5)
        return result
    with patch.object(w,"native",synchronized), ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(decide,[card,card]))
    assert results.count(True) == results.count(stale) == 1 and len(calls)==before+1
    assert calls[-1]["interaction"]["permission"] == {"allow":True, "scope":"PERMISSION_SCOPE_ONCE"}
    w.native_approvals = NativeApprovals(str(root),w.field,root)
    assert read() is None and decide(card) == stale
    # An inactive SQLite snapshot can only be used with no side files.
    db_file = root/"idle.db"
    sqlite3.connect(db_file).close()
    assert w.sealed_snapshot(db_file)
    for suffix in ("-wal", "-journal", "-shm"):
        item = Path(str(db_file)+suffix)
        item.touch()
        assert w.sealed_snapshot(db_file) is None
        item.unlink()
    print("PASS host-managed approvals after a week, desktop withdrawal, ambiguity and checkpoint guards")
