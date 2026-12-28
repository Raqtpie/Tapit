"""No AGY process. Exercise opt-in local edit approval against a synthetic waiting step."""
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import uuid
from unittest.mock import patch


def uid():
    return str(uuid.uuid4())


def blob(field, data):
    tag = field*8 + 2
    prefix = bytes([tag]) if tag < 128 else bytes([128 | tag & 127, tag >> 7])
    return prefix + bytes([len(data)]) + data


plugin = Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as td:
    root = Path(td).resolve()
    work = root/"src"
    work.mkdir()
    file = work/"hello.py"
    source = "unrelated = 0\nvalue = 10\nprint(value)\n"
    file.write_text(source)
    sid, trajectory = uid(), uid()
    code = (plugin/"worker.py").read_text()
    for k, v in dict(SESSION=sid, ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@"+k+"@@", repr(v))
    (root/"worker.py").write_text(code)
    (root/"enabled").write_text(sid)
    sys.path[:0] = [str(root),str(plugin)]
    import worker as w
    from native_approval import NativeApprovals, edit_details
    w.SOURCE = root
    w.current = lambda _: ("3","running",4,"")
    raw_step = b"\x20\x09" + blob(5,blob(4,blob(1,b"call"))) + blob(56,blob(21,blob(4,b"test")))
    raw = blob(4, trajectory.encode()) + blob(8,blob(1,raw_step)+b"\x10\x05")
    w.pending_summary = lambda _: raw
    args = dict(Path=str(file), Target="value = 10", Replacement="value = 12")
    spec = dict(resource=dict(action="write_file",target=str(file)),
                triggerSource=dict(type="TYPE_DEFAULT_FALLBACK"),approvalScopeFilter=["PERMISSION_SCOPE_ONCE"])
    row = dict(type="CORTEX_STEP_TYPE_GENERIC",status="CORTEX_STEP_STATUS_WAITING",
               metadata=dict(toolCall=dict(id="call",name="edit_file")),
               requestedInteraction=dict(permission=spec),generic=dict(args=args))
    calls = []
    def native(method, payload):
        if method == "GetConversationMetadata":
            return dict(trajectoryId=trajectory, numSteps=6)
        if method == "GetCascadeTrajectorySteps":
            return dict(steps=[row])
        assert method == "HandleCascadeUserInteraction"
        calls.append(payload)
        return {}
    w.native = native
    def read(**options):
        body = dict(session_id=sid, include_changes=True, include_host_lifetime=True)
        body.update(options)
        return w.dispatch(dict(op="read",body=body)).get("approval")
    def approve(card):
        body = dict({k:card[k] for k in w.REF}, choice="once")
        return w.dispatch(dict(op="decide",body=body))

    env = {"__file__":str(root/"testhook.py")}
    exec(compile((plugin/"hook.py").read_text().split("try:\n    print(json.dumps(handle()))")[0],
                 "testhook","exec"), env)
    w.atomic(w.submission(sid), dict(hash=w.hashlib.sha256(b"remote").hexdigest(), base="3", at=w.time.time()))
    def pretool(**extra):
        event = dict(hookEventName="PreToolUse",conversationId=sid,rootConversationId=sid,
                     toolCall=dict(name="edit_file",id="call",args=args),lastUserInput="remote")
        event.update(extra)
        with patch.object(sys,"stdin",io.StringIO(json.dumps(event))):
            return env["handle"]()

    scope = root/"scope.json"
    st = work.stat()
    grant = dict(edit_root=str(work), edit_identity=f"{st.st_dev}:{st.st_ino}")
    for disabled in ({}, dict(edit_root=str(work)), dict(command_root=str(work),command_identity=grant["edit_identity"])):
        scope.write_text(json.dumps(disabled))
        assert pretool() == {} and read() is None
    w.native_approvals = NativeApprovals(work,w.field,root)
    with patch.object(w,"WRITE_ROOT",str(work)):
        assert read() is None  # Full-file writes do not authorize partial edits.
    w.native_approvals = NativeApprovals("",w.field,root,w.edit_root)
    scope.write_text(json.dumps(grant))
    caps = w.dispatch(dict(op="capabilities"))
    assert caps["edit"] and not caps["commands"] and not caps["write"]
    assert pretool() == {} and pretool(rootConversationId=uid()) == {}
    assert read(include_changes=False) is None
    first = read()
    assert first["host_managed"] and first["expires_at_ms"] == 0
    assert read(include_changes=False) is None and read() == first
    assert first["details"] == dict(operation="replace",target_kind="file",negative="decline",target="hello.py",
        content="--- a/hello.py\n+++ b/hello.py\n@@ -2 +2 @@\n-value = 10\n+value = 12\n")
    assert str(root) not in json.dumps(first) and "unrelated" not in first["details"]["content"]
    assert read(include_host_lifetime=False) is None
    stale = {"unavailable":True}
    for bad in (dict(Path=str(root/"out.py")),dict(Target=""),dict(Target="absent"),dict(Target=" "),
                dict(ArtifactMetadata={}),dict(ReplaceAll=True),dict(Replacement=args["Target"]),
                dict(Replacement="bad\u202e"),dict(Replacement="z"*16385)):
        with patch.dict(args,bad):
            assert pretool() == {} and read() is None and approve(first) == stale
    for bad in (dict(triggerSource=dict(type="TYPE_FORCE_ASK_HOOK")),dict(onceCoversTask=True),dict(approvalScopeFilter=["PERMISSION_SCOPE_PROJECT"]),
                dict(workflowCall={}),dict(triggerSource=dict(type="TYPE_SECURE_MODE")),
                dict(resource=dict(action="write_file",target=str(work)))):
        with patch.dict(spec,bad):
            assert read() is None
    for name in (".hidden.py","keys.go","private_key.ts","secrets.md","file.bin","settings.json"):
        trial = work/name
        trial.write_text(source)
        assert not edit_details(dict(args,Path=str(trial)),work)
    link = work/"soft.py"
    link.symlink_to(file)
    assert not edit_details(dict(args,Path=str(link)),work)
    hard = work/"hard.py"
    os.link(file,hard)
    assert not edit_details(args,work)
    hard.unlink()
    for bad in (source*2,source+"\x00",source+"\r\n",source+"x"*65536,source+"password = '<fixture>'\n"):
        file.write_text(bad)
        assert read() is None
    file.write_text("aaa")
    assert not edit_details(dict(args,Target="aa"),work)  # Overlapping matches.
    file.write_text("value = 10")
    assert read()["details"]["content"].count("\\ No newline at end of file") == 2
    file.write_text(source)
    card = read()
    with patch.dict(args,Target="10",Replacement="12"):
        assert approve(card) == stale  # Same diff, different requested operation.
    card = read()
    file.write_text(source+"# local edit\n")
    assert approve(card) == stale
    card = read()
    replacement = work/"tmp.py"
    replacement.write_text(file.read_text())
    replacement.replace(file)
    assert approve(card) == stale
    card = read()
    scope.write_text("{}")
    assert approve(card) == stale and not calls
    scope.write_text(json.dumps(grant))
    card = read()
    moved = work.rename(root/"previous")
    work.mkdir()
    file.write_text(source)
    assert read() is None and approve(card) == stale and pretool() == {}
    file.unlink()
    work.rmdir()
    moved.rename(work)
    card = read()
    with patch.dict(row,completedInteractions=[{}]):
        assert read() is None and approve(card) == stale
    assert not calls
    card = read()
    assert approve(card) is True and approve(card) == stale
    assert calls == [dict(cascadeId=sid,interaction=dict(trajectoryId=trajectory,stepIndex=5,
                          permission=dict(allow=True,scope="PERMISSION_SCOPE_ONCE")))]
    w.native_approvals = NativeApprovals("",w.field,root,w.edit_root)
    assert read() is None and approve(card) == stale and len(calls) == 1
    assert file.read_text() == source+"# local edit\n"  # The plugin itself never writes the file.
    print("PASS separate edit opt-in, unified diff, sensitive files, stale identities, desktop withdrawal and restart")
