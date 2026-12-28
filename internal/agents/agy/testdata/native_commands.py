"""Sanitized 2.43.1 terminal event shape. No command execution or live host."""
from concurrent.futures import ThreadPoolExecutor
import io
import json
from pathlib import Path
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import threading
import uuid
from unittest.mock import patch


def uid():
    return str(uuid.uuid4())


def varint(n):
    return bytes([n]) if n < 128 else bytes([128 | n & 127])+varint(n>>7)


def f(number, value):
    if type(value) is int:
        return varint(number<<3)+varint(value)
    if isinstance(value,str):
        value=value.encode()
    return varint(number<<3|2)+varint(len(value))+value


plugin=Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as td:
    root=Path(td).resolve()
    work=root/"isolated"
    work.mkdir()
    sid, trajectory, call, owner=[uid() for _ in range(4)]
    code=(plugin/"worker.py").read_text()
    for k,v in dict(SESSION=sid,ROOT=str(root),WRITE_ROOT="",NATIVE_STOP=False).items():
        code=code.replace("@@"+k+"@@",repr(v))
    (root/"worker.py").write_text(code)
    sys.path[:0]=[str(root),str(plugin)]
    import worker as w
    w.SOURCE=root/".gemini/antigravity"
    (w.SOURCE/"conversations").mkdir(parents=True)
    index=w.SOURCE/"conversation_summaries.db"
    with sqlite3.connect(index) as db:
        db.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,
            nesting_depth,killed,step_count,status,last_modified_time,not_fully_idle,raw_summary)""")
        db.execute("INSERT INTO conversation_summaries VALUES(?,?,'fixture','',0,0,3,'CASCADE_RUN_STATUS_RUNNING',1,1,NULL)",
                   (sid,uid()))
    with sqlite3.connect(w.SOURCE/"conversations"/(sid+".db")) as db:
        db.execute("CREATE TABLE steps(idx,step_type,status,step_payload)")
        db.execute("INSERT INTO steps VALUES(0,14,3,NULL),(1,15,3,NULL),(2,132,9,NULL)")
    (root/"owner").write_text(owner)
    (root/"enabled").write_text(sid)
    st=work.stat()
    scope=root/"scope.json"
    grant=dict(command_root=str(work),command_identity=f"{st.st_dev}:{st.st_ino}",native_command=True)
    scope.write_text(json.dumps(grant))
    w.atomic(w.submission(sid),dict(hash=w.hashlib.sha256(b"remote").hexdigest(), base="0", at=w.time.time()))
    hook={"__file__":str(root/"hook.py")}
    script=(plugin/"hook.py").read_text().split("try:\n    print(json.dumps(handle()))")[0]
    exec(compile(script,"testhook","exec"),hook)
    line='/bin/echo "TAPITAGY34" && /bin/echo done | cat'
    args=dict(CommandLine=line,WaitMsBeforeAsync=5000,toolSummary="fixture")
    event=dict(hookEventName="PreToolUse",conversationId=sid,rootConversationId=sid,
               cwd=str(work),workspacePaths=[str(work)],stepIdx=2,lastUserInput="remote",
               toolCall=dict(id=call,name="run_command",args=args))

    def pretool(**changes):
        with patch.object(sys,"stdin",io.StringIO(json.dumps(dict(event,**changes)))):
            return hook["handle"]()

    caps=w.dispatch(dict(op="capabilities"))
    assert caps["commands"] and caps["native_command"] and not caps["write"]
    for bad in (dict(cwd="other",workspacePaths=[]),dict(cwd=""),dict(workspacePaths=[]),
                dict(workspacePaths=[str(work),str(root)]),dict(rootConversationId=uid()),
                dict(stepIdx=None),dict(stepIdx=0),dict(stepIdx=True)):
        assert pretool(**bad)=={}
    for bad in (dict(WaitMsBeforeAsync=True),dict(WaitMsBeforeAsync="1e4"),dict(WaitMsBeforeAsync="05"),
                dict(WaitMsBeforeAsync="0"),dict(BypassSandbox=True),dict(IsDaemon=True),dict(Cwd=str(work)),
                dict(CommandLine="different\ncommand")):
        with patch.dict(args,bad):
            assert pretool()=={}
    with patch.dict(args):
        del args["WaitMsBeforeAsync"]
        assert pretool()=={}
    assert not list(root.glob("terminal-*"))
    # Launch the unmodified hook entry point with a private HOME. It must
    # leave the normal desktop policy untouched even when the sidecar is offline.
    library=root/"sidecars/link"
    library.mkdir(parents=True)
    for module in plugin.glob("*.py"):
        if module.name!="worker.py":
            shutil.copyfile(module, (root if module.name=="hook.py" else library)/module.name)
    (library/"worker.py").write_text(code)
    reply=subprocess.run([sys.executable,"-IB","./hook.py"],cwd=root, input=json.dumps(event).encode(),
                         env=dict(HOME=str(root),PATH="/usr/bin:/bin"),capture_output=True,timeout=5,check=True)
    prompt=json.loads(reply.stdout)
    assert prompt=={} and not caps["hook_pending"]
    assert pretool()=={}
    marker,=root.glob("terminal-*")
    assert not marker.read_bytes()
    reason="native fallback"
    pre=dict(decision="allow")
    tool=dict(id=call,name="run_command",argumentsJson=json.dumps(args),thinkingSignature="PRIVATE")
    spec=dict(resource=dict(action="command",target=line),reason=reason,shellName="zsh",
              triggerSource=dict(type="TYPE_DEFAULT_FALLBACK"),
              persistSuggestionType="PERSIST_SUGGESTION_TYPE_BLOCKED",actionDescription="PRIVATE")
    row=dict(type="CORTEX_STEP_TYPE_GENERIC",status="CORTEX_STEP_STATUS_WAITING",
             metadata=dict(toolCall=tool,preToolHookResults=[pre]),
             generic=dict(args=dict(args,WaitMsBeforeAsync="5000")),
             requestedInteraction=dict(permission=spec))

    def summary(trigger=5, name="run_command", resource=line, pre_reason="", permit=reason,
                pre_extra=b"", extra=b"", kind=132, idx=2, action="command", permission_extra=b""):
        invocation=f(1,call)+f(2,name)
        fired=f(4,"allow")+(f(5,pre_reason) if pre_reason else b"")+pre_extra
        permission=f(1,f(1,action)+f(2,resource))+f(3,2)+f(4,permit)+f(6,f(1,trigger))+f(7,"zsh")+permission_extra
        step=f(1,kind)+f(4,9)+f(5,f(4,invocation)+f(34,fired))+f(56,f(21,permission))+f(140,b"")+extra
        return f(4,trajectory)+f(8,f(1,step)+f(2,idx))

    raw=summary()
    with sqlite3.connect(index) as db:
        db.execute("UPDATE conversation_summaries SET raw_summary=? WHERE conversation_id=?",(raw,sid))
    meta=dict(trajectoryId=trajectory,numSteps=3,metadata=dict(rootConversationId=sid))
    submitted=[]
    def host(method,payload):
        if method=="GetConversationMetadata":
            assert payload=={"conversationId":sid}
            return meta
        if method=="GetCascadeTrajectorySteps":
            assert payload==dict(cascadeId=sid,stepOffset=meta["numSteps"]-1,disableRehydration=True)
            return {"steps":[row]}
        assert method=="HandleCascadeUserInteraction"
        assert payload==dict(cascadeId=sid,interaction=dict(trajectoryId=trajectory,stepIndex=2,
                           permission=dict(allow=False,scope="PERMISSION_SCOPE_ONCE")))
        submitted.append(payload)
        return {}
    w.native=host
    def rpc(op, **body):
        with socket.socket(socket.AF_UNIX,socket.SOCK_STREAM) as client:
            client.settimeout(5)
            client.connect(str(w.SOCKET))
            client.sendall(json.dumps(dict(op=op,body=body)).encode()+b"\n")
            with client.makefile("rb") as reader:
                result=json.loads(reader.readline())
            assert result["ok"]
            return result["data"]
    def read(managed=True):
        return w.dispatch(dict(op="read",body=dict(session_id=sid,include_host_lifetime=managed,include_native_command=True))).get("approval")
    def deny(card,**updates):
        body={k:card[k] for k in w.REF}
        body["choice"]="deny"
        body.update(updates)
        return w.dispatch(dict(op="decide",body=body))

    stale={"unavailable":True}
    assert read(False) is None
    first=read()
    assert first and first["host_managed"] and first["expires_at_ms"]==0
    with w.UnixServer(w.SOCKET,w.Bridge) as server:
        loop=threading.Thread(target=server.serve_forever,kwargs=dict(poll_interval=.01),daemon=True)
        loop.start()
        try:
            assert rpc("capabilities")["native_command"] is True
            assert "approval" not in rpc("read",session_id=sid)
            assert "approval" not in rpc("read",session_id=sid,include_host_lifetime=True)
            for _ in range(2):
                assert rpc("read",session_id=sid,include_host_lifetime=True,include_native_command=True)["approval"]==first
            assert rpc("decide",**{k:first[k] for k in w.REF},choice="session")==stale
        finally:
            server.shutdown()
            loop.join(2)
    assert first["details"]==dict(operation="command",target_kind="project",negative="decline",target=work.name,content=line)
    assert all(s not in json.dumps(first) for s in (str(root),call,trajectory,reason,"PRIVATE"))
    assert not hasattr(w, "hook_wait")  # No parallel legacy command gate.
    assert deny(first,choice="session")==stale and deny(first,sandboxOverride=True)==stale
    for key in w.REF:
        try:
            assert deny(first,**{key:uid()})==stale
        except ValueError:
            assert key=="session_id"
    assert read()==first and not submitted
    # The visible reason alone is never authority. Matching raw, generic
    # and JSON arguments for a different operation still lack its marker.
    with patch.dict(row["generic"]["args"], WaitMsBeforeAsync="2000"), \
            patch.dict(tool,argumentsJson=json.dumps(dict(args,WaitMsBeforeAsync=2000))):
        assert read() is None
    with patch.dict(row["generic"]["args"],toolSummary="changed"), \
            patch.dict(tool,argumentsJson=json.dumps(dict(args,toolSummary="changed"))):
        assert read() is None
    with patch.object(w,"current",return_value=("1","running",1,"")):
        assert read() is None  # Adjacent turn, same tool, same visible reason.
    with patch.dict(meta,numSteps=4),patch.object(w,"pending_summary",return_value=summary(idx=3)):
        assert read() is None
    old_id=call
    call=uid()
    with patch.dict(tool,id=call),patch.object(w,"pending_summary",return_value=summary()):
        assert read() is None  # Same command proposed by another invocation.
    call=old_id
    old_dir=work.rename(root/"moved")
    work.mkdir()
    assert read() is None and deny(first)==stale
    work.rmdir()
    old_dir.rename(work)
    old_reason="Confirm this one command in Antigravity or Tapit. 1234567890abcdef"
    with patch.object(w,"pending_summary",return_value=summary(pre_reason=old_reason,permit=old_reason)):
        assert read() is None and marker.exists()
    with patch.object(w,"WRITE_ROOT",str(work)):
        assert "approval" not in w.dispatch(dict(op="read",body=dict(session_id=sid,include_host_lifetime=True)))
        assert read()
    for bad in (dict(trigger=3),dict(name="write_file"),dict(resource="different"),dict(permit="other"),
                dict(pre_reason="other"),dict(pre_extra=f(6,"unsafe")),dict(extra=f(28,b"")),
                dict(kind=21),dict(idx=1),dict(action="write_file"),dict(pre_extra=f(1,1)),
                dict(permission_extra=f(8,b"\x05")),dict(permission_extra=f(9,1)),dict(extra=f(133,b""))):
        with patch.object(w,"pending_summary",return_value=summary(**bad)):
            assert read() is None
    for bad in (dict(reason="changed"),dict(shellName="other"),dict(onceCoversTask=True),
                dict(workflowCall={}),dict(reviewBypassDuration={}),dict(approvalScopeFilter=["PERMISSION_SCOPE_PROJECT"]),
                dict(approvalScopeFilter=["PERMISSION_SCOPE_ONCE","PERMISSION_SCOPE_CONVERSATION"]),
                dict(persistMatchesConversation=True),dict(reviewBypassLabel="other"),
                dict(triggerSource={"type":"TYPE_FORCE_ASK_HOOK","detail":"different"}),
                dict(persistSuggestionType="PERSIST_SUGGESTION_TYPE_SUGGESTED"),
                dict(resource=dict(action="command",target="another"))):
        with patch.dict(spec,bad):
            assert read() is None
    for bad in (dict(CommandLine="different"),dict(WaitMsBeforeAsync="20"),dict(BypassSandbox=True),
                dict(IsDaemon=True),dict(TerminalId="other"),dict(Env={})):
        with patch.dict(row["generic"]["args"],bad):
            assert read() is None
    for changed in (dict(decision="force_ask"),dict(reason="other"),dict(overwrite={}),dict(permissionOverrides=[])):
        with patch.dict(pre,changed):
            assert read() is None
    for bad in (dict(rootConversationId=uid()),dict(parentConversationId=uid()),dict(nestingDepth=1)):
        with patch.dict(meta["metadata"],bad):
            assert read() is None
    with patch.dict(tool,argumentsJson=json.dumps(dict(args,BypassSandbox=True))):
        assert read() is None
    with patch.dict(tool,argumentsJson='{"CommandLine":"other",'+json.dumps(args)[1:]):
        assert read() is None
    with patch.dict(row["metadata"],preToolHookResults=[pre,pre]):
        assert read() is None
    with patch.dict(row["metadata"],modifiedToolCall={}):
        assert read() is None
    with patch.dict(row,completedInteractions=[{}]):
        assert read() is None
    # Replay both observed *completed* shapes. Neither may present a new
    # approval nor issue a second response back to the host.
    for outcome, decision in (("DONE",dict(allow=True)),("ERROR",dict(userDenyInstruction="fixture"))):
        card=read()
        close=dict(request=dict(permission=spec),
                   response=dict(trajectoryId=trajectory,stepIndex=2,
                                 permission=dict(scope="PERMISSION_SCOPE_ONCE",**decision)))
        with patch.dict(row,status="CORTEX_STEP_STATUS_"+outcome,completedInteractions=[close]):
            row.pop("requestedInteraction")
            assert read() is None and deny(card)==stale and not submitted
    for change in (dict(native_command=False),dict(command_identity="stale"),dict(native_command="true")):
        card=read()
        scope.write_text(json.dumps(dict(grant,**change)))
        assert not w.dispatch(dict(op="capabilities"))["native_command"]
        assert read() is None and deny(card)==stale
        scope.write_text(json.dumps(grant))
    card=read()
    marker.unlink()
    assert read() is None and deny(card)==stale
    assert pretool()==prompt
    card=read()
    (root/"owner").write_text(uid())
    assert deny(card)==stale and read() is None
    (root/"owner").write_text(owner)
    assert not submitted
    # The desktop can answer first. The original phone card must disappear.
    card=read()
    with patch.dict(meta,numSteps=4),patch.object(w,"pending_summary",return_value=None):
        assert read() is None and deny(card)==stale and marker.exists()
    old=read()
    w.native_approvals=w.NativeApprovals("",w.field,root,w.edit_root,w.native_command_scope)
    card=read()
    assert old!=card and deny(old)==stale and not submitted
    gate=threading.Barrier(2)
    def simultaneous(method,payload):
        result=host(method,payload)
        if method=="GetCascadeTrajectorySteps":
            gate.wait(4)
        return result
    with patch.object(w,"native",simultaneous),ThreadPoolExecutor(2) as pool:
        results=list(pool.map(deny,[card,card]))
    assert results.count(True)==results.count(stale)==1 and len(submitted)==1
    assert not marker.exists() and len(list(root.glob("decided-*")))==1
    w.native_approvals=w.NativeApprovals("",w.field,root,w.edit_root,w.native_command_scope)
    assert read() is None and deny(card)==stale and pretool()=={}
    assert not w.dispatch(dict(op="capabilities"))["hook_pending"]
    # An independently answered prompt has no local decision marker. Only
    # retire its empty binding after the corresponding turn actually ended.
    call = uid()
    event["toolCall"]["id"]=call
    tool["id"]=call
    assert pretool()==prompt
    waiting,=root.glob("terminal-*")
    actual=summary()
    with patch.object(w,"pending_summary",return_value=actual):
        card=read()
        assert card and waiting.exists()
    unrelated = waiting.with_name(waiting.name[:-64]+"note")
    unrelated.write_text("keep")
    previous = root/("terminal-"+"0"*64)
    previous.touch()
    with patch.object(w,"current",return_value=("4","completed",6,"")):
        assert read() is None and waiting.exists()
    with patch.object(w,"current",return_value=("0","completed",3,"")):
        assert read() is None and deny(card)==stale
    assert not waiting.exists() and previous.exists() and unrelated.read_text()=="keep"
    assert len(list(root.glob("decided-*")))==1 and len(submitted)==1

    # Loss before submission can be retried with the same card. Loss after
    # the host call is ambiguous, so the binding is consumed across restart.
    call=uid()
    event["toolCall"]["id"]=call
    tool["id"]=call
    assert pretool()==prompt
    actual=summary()
    with patch.object(w,"pending_summary",return_value=actual):
        card=read()
        with patch.object(w,"native",side_effect=TimeoutError()):
            try:
                deny(card)
            except TimeoutError:
                pass
            else:
                raise AssertionError("unavailable verification acknowledged")
        assert read()==card and len(submitted)==1
        def lost(method,payload):
            response=host(method,payload)
            if method=="HandleCascadeUserInteraction":
                raise TimeoutError()
            return response
        with patch.object(w,"native",lost):
            try:
                deny(card)
            except TimeoutError:
                pass
            else:
                raise AssertionError("unconfirmed decline acknowledged")
        assert read() is None and deny(card)==stale and len(submitted)==2
        w.native_approvals=w.NativeApprovals("",w.field,root,w.edit_root,w.native_command_scope)
        assert read() is None and deny(card)==stale and pretool()=={}
        assert len(list(root.glob("decided-*")))==2
        assert set(root.glob("terminal-*"))=={previous,unrelated}
    print("PASS scoped native command prompt, exact desktop anchors, withdrawal, restart and concurrent one-time refusal")
