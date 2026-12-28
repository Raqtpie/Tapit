"""Desktop 2.43.1 conversation-only directory proposal. No live AGY or agent."""
from concurrent.futures import ThreadPoolExecutor
import io
import json
from pathlib import Path
import socket
import sys
import tempfile
import threading
from unittest.mock import patch
import uuid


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


plugin = Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as temp:
    base = Path(temp).resolve()
    state, work = base/"home"/"agy", base/"fixtures"
    state.mkdir(parents=True)
    state.chmod(0o700)
    work.mkdir()
    sid, trajectory, call, owner = (uid() for _ in range(4))
    code = (plugin/"worker.py").read_text()
    for k,v in dict(SESSION=sid, ROOT=str(state), WRITE_ROOT="", NATIVE_STOP=False).items():
        code=code.replace("@@"+k+"@@",repr(v))
    (state/"worker.py").write_text(code)
    sys.path[:0]=[str(state),str(plugin)]
    import worker as w
    w.SOURCE=base/"synthetic"
    w.current=lambda session: ("6","running",7,"")
    (state/"owner").write_text(owner)
    (state/"enabled").write_text(sid)
    st=work.stat()
    grant=dict(session_write_root=str(work),session_write_identity=f"{st.st_dev}:{st.st_ino}")
    scope=state/"scope.json"
    path=work/"blank52.txt"
    args=dict(Path=str(path), Content="", Overwrite=False)
    event=dict(hookEventName="PreToolUse",conversationId=sid,rootConversationId=sid,
               stepIdx=8,lastUserInput="desktop",toolCall=dict(id=call,name="write_file",args=args))
    hook={"__file__":str(state/"hook.py")}
    script=(plugin/"hook.py").read_text().split("try:\n    print(json.dumps(handle()))")[0]
    exec(compile(script,"testhook","exec"),hook)

    def pretool(**changes):
        with patch.object(sys,"stdin",io.StringIO(json.dumps(dict(event,**changes)))):
            return hook["handle"]()

    def markers():
        return list(state.glob("directory-*"))

    def caps():
        return w.dispatch(dict(op="capabilities"))

    # A generic project selection or any other approval flag is insufficient.
    assert not caps()["session_write_root"] and pretool()=={} and not markers()
    for cfg in (dict(write_root=str(work)),dict(edit_root=str(work)),
                dict(grant,session_write_identity="stale"),dict(grant,edit_root=str(base)),
                dict(grant,edit_root=str(work/"nested")),dict(grant,session_write_root=str(base/"missing"))):
        scope.write_text(json.dumps(cfg))
        assert not caps()["session_write_root"] and pretool()=={} and not markers()
    scope.write_text(json.dumps(grant))
    with patch.object(w,"WRITE_ROOT",str(work)):
        assert not caps()["session_write_root"]
        with patch.dict(hook,WRITE_ROOT=str(work)):
            assert pretool()=={} and not markers()
    assert caps()["session_write_root"]==str(work)
    assert not any(caps()[k] for k in ("write","edit","commands"))
    for changed in (dict(rootConversationId=uid()),dict(conversationId=uid()),dict(stepIdx=6),
                    dict(stepIdx=True),dict(hookEventName="PostToolUse")):
        assert pretool(**changed)=={} and not markers()
    for changed in (dict(Overwrite=True),dict(Overwrite=0),dict(Overwrite="false"),dict(Append=False),
                    dict(ArtifactMetadata={}),dict(Path=str(work/".hidden.md")),dict(Path=str(work/"other.py")),
                    dict(Path=str(work/"nested/file.txt")),dict(Path=str(base/"other.txt")),
                    dict(Path=str(work)+"/./name.txt"),dict(Content="x"*4097),dict(Content="\u202e")):
        with patch.dict(args,changed):
            assert pretool()=={} and not markers()
    # The same local flag can never release a phone-originated tool call.
    w.atomic(w.submission(sid),dict(hash=w.hashlib.sha256(b"remote").hexdigest(), base="6", at=w.time.time()))
    assert pretool(lastUserInput="remote")=={} and not markers()
    assert pretool(lastUserInput=None)=={} and not markers()
    path.touch()
    assert pretool()=={} and not markers()
    path.unlink()
    path.symlink_to(base/"absent")
    assert pretool()=={} and not markers()
    path.unlink()
    assert pretool()=={}  # Observe, never ask, force, approve, or override.
    marker,=markers()
    assert marker.read_bytes()==b"" and pretool()=={} and markers()==[marker]

    tool=dict(id=call,name="write_file",argumentsJson=json.dumps(args),thinkingSignature="FILTER")
    spec=dict(resource=dict(action="write_file",target=str(path)),
              suggestedPersistPattern=str(work), persistSuggestionType="PERSIST_SUGGESTION_TYPE_SUGGESTED",
              triggerSource=dict(type="TYPE_DEFAULT_FALLBACK"),actionDescription="FILTER")
    row=dict(type="CORTEX_STEP_TYPE_GENERIC",status="CORTEX_STEP_STATUS_WAITING",
             metadata=dict(toolCall=tool,preToolHookResults=[dict(decision="allow")]),
             generic=dict(args=dict(args,Overwrite="false")),requestedInteraction=dict(permission=spec))
    metadata=dict(trajectoryId=trajectory,numSteps=9,metadata=dict(rootConversationId=sid))

    def summary(pattern=str(work),trigger=5,suggestion=1,extra=b"",step_extra=b"",pre="allow",idx=8):
        read=f(1,"write_file")+f(2,str(path))
        policy=f(1,read)+f(2,pattern)+f(3,suggestion)+f(6,f(1,trigger))+extra
        attributes=f(4,f(1,call)+f(2,"write_file"))+f(34,f(4,pre))
        step=f(1,132)+f(4,9)+f(5,attributes)+f(56,f(21,policy))+f(140,b"")+step_extra
        return f(4,trajectory)+f(8,f(1,step)+f(2,idx))

    w.pending_summary=lambda session: summary()
    submissions=[]

    def host(method,payload):
        if method=="GetConversationMetadata":
            assert payload==dict(conversationId=sid)
            return metadata
        if method=="GetCascadeTrajectorySteps":
            assert payload==dict(cascadeId=sid,stepOffset=8,disableRehydration=True)
            return dict(steps=[row])
        assert method=="HandleCascadeUserInteraction" and payload["cascadeId"]==sid
        reply=payload["interaction"]
        assert reply["trajectoryId"]==trajectory and reply["stepIndex"]==8
        assert set(reply)=={"trajectoryId","stepIndex","permission"}
        submissions.append(reply["permission"])
        return {}

    w.native=host
    body=dict(session_id=sid,include_host_lifetime=True,include_approval_scopes=True)
    stale={"unavailable":True}

    def read(**changes):
        return w.dispatch(dict(op="read",body=dict(body,**changes)))

    def decision(card,choice="directory_session",**changes):
        request={k:card[k] for k in w.REF}
        request.update(choice=choice,**changes)
        return w.dispatch(dict(op="decide",body=request))

    def restart():
        w.native_approvals=w.NativeApprovals("",w.field,state,directory_scope=w.directory_scope)

    def begin():
        global call
        call=uid()
        tool["id"]=event["toolCall"]["id"]=call
        assert pretool()=={}
        return read()["approval"]

    for unsupported in (dict(include_host_lifetime=False),dict(include_approval_scopes=False),
                        dict(include_approval_scopes=1)):
        assert set(read(**unsupported))=={"delta"}
        with patch.object(w,"WRITE_ROOT",str(base/"separate")):
            assert set(read(**unsupported))=={"delta"}
    first=read()
    assert set(first)=={"approval"}
    card=first["approval"]
    assert card["host_managed"] and card["expires_at_ms"]==0
    assert card["details"] == dict(operation="create",target_kind="file",target=str(path),content="",
                                   directory_access="write",session_directory=str(work),negative="decline")
    assert all(k not in json.dumps(card) for k in (trajectory,call,"FILTER"))
    assert decision(card,"session")==stale and decision(card,"always")==stale
    assert decision(card,session_directory=str(base))==stale
    for key in w.REF:
        if key!="session_id":
            assert decision(card,**{key:uid()})==stale
    assert read()==first and not submissions

    # A real Unix bridge must strip the option when scope support is absent.
    with w.UnixServer(w.SOCKET,w.Bridge) as server:
        loop=threading.Thread(target=server.serve_forever,kwargs=dict(poll_interval=.01),daemon=True)
        loop.start()
        try:
            for request in (dict(session_id=sid),body):
                with socket.socket(socket.AF_UNIX,socket.SOCK_STREAM) as client:
                    client.settimeout(5)
                    client.connect(str(w.SOCKET))
                    client.sendall(json.dumps(dict(op="read",body=request)).encode()+b"\n")
                    with client.makefile("rb") as reader:
                        reply=json.loads(reader.readline())
                    assert reply["ok"] and (reply["data"]==first if request==body else set(reply["data"])=={"delta"})
        finally:
            server.shutdown()
            loop.join(2)

    for bad in (dict(pattern=str(base)),dict(pattern=str(work)+"/*"),dict(trigger=4),dict(trigger=6),
                dict(suggestion=2),dict(pre="force_ask"),dict(extra=f(8,b"\x01")),dict(extra=f(9,1)),
                dict(extra=f(10,1)),dict(extra=f(11,b"")),dict(extra=f(12,b"")),dict(extra=f(13,"x")),
                dict(step_extra=f(133,b"")),dict(step_extra=f(147,b"")),dict(idx=9)):
        with patch.object(w,"pending_summary",return_value=summary(**bad)):
            assert "approval" not in read()
    for bad in (dict(suggestedPersistPattern=str(base)),dict(persistSuggestionType="PERSIST_SUGGESTION_TYPE_BLOCKED"),
                dict(triggerSource=dict(type="TYPE_SECURE_MODE")),dict(approvalScopeFilter=["PERMISSION_SCOPE_ONCE"]),
                dict(onceCoversTask=True),dict(workflowCall={}),dict(reviewBypassDuration={}),
                dict(persistMatchesConversation=True),dict(resource=dict(action="write_file",target=str(work)))):
        with patch.dict(spec,bad):
            assert "approval" not in read()
    for bad in (dict(rootConversationId=uid()),dict(nestingDepth=1),dict(parentConversationId=uid())):
        with patch.dict(metadata["metadata"],bad):
            assert "approval" not in read()
    for value in ("true",True,False,0,"False",None):
        with patch.dict(row["generic"]["args"],Overwrite=value):
            assert "approval" not in read()
    for bad in (dict(Overwrite=0),dict(Overwrite="false"),dict(Content="different"),dict(Append=True)):
        with patch.dict(tool,argumentsJson=json.dumps(dict(args,**bad))):
            assert "approval" not in read()
    with patch.dict(tool,argumentsJson='{"Path":"other",'+json.dumps(args)[1:]):
        assert "approval" not in read()
    with patch.dict(row["metadata"],modifiedToolCall={}):
        assert "approval" not in read()
    with patch.dict(row["metadata"],preToolHookResults=[]):
        assert "approval" not in read()
    card=read()["approval"]
    path.touch()
    assert decision(card)==stale
    path.unlink()
    card=read()["approval"]
    old=work.rename(base/"moved")
    work.mkdir()
    assert decision(card)==stale and not caps()["session_write_root"]
    work.rmdir()
    old.rename(work)
    card=read()["approval"]
    (state/"owner").write_text(uid())
    assert decision(card)==stale and "approval" not in read()
    (state/"owner").write_text(owner)
    card=read()["approval"]
    with patch.object(w,"pending_summary",return_value=None):
        assert "approval" not in read() and decision(card)==stale and not submissions
    old=read()["approval"]
    restart()
    card=read()["approval"]
    assert old!=card and decision(old)==stale and not submissions
    gate=threading.Barrier(2)
    def simultaneous(method,payload):
        result=host(method,payload)
        if method=="GetCascadeTrajectorySteps":
            gate.wait(4)
        return result
    with patch.object(w,"native",simultaneous),ThreadPoolExecutor(2) as pool:
        results=list(pool.map(decision,[card,card]))
    assert results.count(stale)==results.count(True)==1 and len(submissions)==1
    expected=dict(allow=True,scope="PERMISSION_SCOPE_CONVERSATION",persistGrants=dict(allow=["write_file("+str(work)+")"]))
    assert submissions.pop()==expected and not markers()
    restart()
    assert "approval" not in read() and decision(card)==stale and pretool()=={} and not markers()
    for choice in ("once","deny"):
        card=begin()
        assert decision(card,choice)==True
        assert submissions.pop()==dict(allow=choice=="once",scope="PERMISSION_SCOPE_ONCE")
        assert decision(card)==stale and not submissions and not markers()
    card=begin()
    def lost(method,payload):
        result=host(method,payload)
        if method=="HandleCascadeUserInteraction":
            raise TimeoutError()
        return result
    with patch.object(w,"native",lost):
        try:
            decision(card)
        except TimeoutError:
            pass
        else:
            raise AssertionError("lost receipt acknowledged")
    restart()
    assert submissions==[expected] and decision(card)==stale and "approval" not in read()
    card=begin()
    with patch.object(w,"current",return_value=("6","completed",9,"")):
        assert "approval" not in read() and not markers() and decision(card)==stale
    assert submissions==[expected] and not list(work.iterdir())
    print("PASS passive native directory proposal, isolation, revalidation, conversation scope, restart and replay")
    scope.write_text(json.dumps({"dynamic_directories":True}))
    w.native_approvals=w.NativeApprovals("",w.field,state,directory_scope=w.directory_scope,
                                       dynamic_scope=w.dynamic_directory)
    body["include_approval_scopes"]=True
    card=begin()
    assert card["details"]["target"]==str(path) and card["details"]["session_directory"]==str(work)
    assert decision(card,directory_levels=10000)==stale
    assert decision(card,directory_levels=1)==True
    assert submissions.pop()==dict(allow=True,scope="PERMISSION_SCOPE_CONVERSATION",
                                   persistGrants=dict(allow=["write_file("+str(base)+")"]))
    assert decision(card,directory_levels=1)==stale
    print("PASS dynamic AGY write parent receipt")
