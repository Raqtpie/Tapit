"""Conditional AGY approval scopes. Host steps here are synthetic, never live.

The existing 2.43.1 directory/command fixtures supply the envelope. Explicit
read and command proposals below are contract cases, not desktop captures.
Only the Tapit hook, sidecar and in-memory host stub run. No tool is executed.
"""
from concurrent.futures import ThreadPoolExecutor
import io
import json
from pathlib import Path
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


def grant(kind, directory):
    st = directory.stat()
    return {kind+"_root":str(directory), kind+"_identity":f"{st.st_dev}:{st.st_ino}"}


ONCE = "PERMISSION_SCOPE_ONCE"
SESSION = "PERMISSION_SCOPE_CONVERSATION"
STALE = {"unavailable":True}
plugin = Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as temp:
    base = Path(temp).resolve()
    state, work, texts = base/"tapit/agy", base/"project", base/"texts"
    for directory in (state, work, texts):
        directory.mkdir(mode=0o700,parents=True)
    sid, trajectory, owner = (uid() for _ in range(3))
    code = (plugin/"worker.py").read_text()
    for k,v in dict(SESSION=sid, ROOT=str(state), WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@"+k+"@@",repr(v))
    (state/"worker.py").write_text(code)
    sys.path[:0] = [str(state),str(plugin)]
    import worker as w
    w.SOURCE=base/"synthetic"
    w.current=lambda _: ("4","running",5,"")
    (state/"owner").write_text(owner)
    (state/"enabled").write_text(sid)
    scope=state/"scope.json"
    read_grant=grant("session_read",texts)
    commands=dict(grant("command",work),native_command=True)
    single=dict(commands,outside_sandbox=True)
    both=dict(single,session_approvals=True)
    script=(plugin/"hook.py").read_text().split("try:\n    print(json.dumps(handle()))")[0]
    env={"__file__":str(state/"hook.py")}
    exec(compile(script,"scope_hook","exec"),env)
    receipts=[]

    def configure(config):
        scope.write_text(json.dumps(config))
        return w.dispatch(dict(op="capabilities"))

    def hook(**changes):
        with patch.object(sys,"stdin",io.StringIO(json.dumps(dict(event,**changes)))):
            return env["handle"]()

    def start(tool, args):
        global call,event
        call=uid()
        event=dict(hookEventName="PreToolUse",conversationId=sid,rootConversationId=sid,
                   lastUserInput="desktop",cwd=str(work),workspacePaths=[str(work)],stepIdx=6,
                   toolCall=dict(name=tool,id=call,args=args))
        return hook()

    def waiting(gate, pattern=None, scopes=(), description=None, count=1):
        global row,raw,spec,tool,policy
        data=event["toolCall"]
        args=data["args"]
        command=data["name"]=="run_command"
        action="command" if command else "read_file"
        target=args["CommandLine" if command else "Path"]
        spec=dict(resource=dict(action=action,target=target))
        policy=f(1,f(1,action)+f(2,target))
        assert gate=={}
        pre={"decision":"allow"}
        fired=f(4,pre["decision"])
        if pattern is not None:
            spec.update(suggestedPersistPattern=pattern,persistSuggestionType="PERSIST_SUGGESTION_TYPE_SUGGESTED")
            policy+=f(2,pattern)+f(3,1)
        spec["triggerSource"]=dict(type="TYPE_DEFAULT_FALLBACK")
        policy+=f(6,f(1,5))
        if command:
            spec["shellName"]="zsh"
            policy+=f(7,"zsh")
        if description is not None:
            spec.update(actionDescription=description)
            policy+=f(5,description)
        if scopes:
            spec["approvalScopeFilter"]=list(scopes)
            policy+=f(8,bytes({ONCE:1,SESSION:2}[v] for v in scopes))
        raw=summary(policy,fired,count)
        tool=dict(id=call,name=data["name"],argumentsJson=json.dumps(args))
        generic={k:v if isinstance(v,str) else json.dumps(v) for k,v in args.items()}
        row=dict(type="CORTEX_STEP_TYPE_GENERIC",status="CORTEX_STEP_STATUS_WAITING",
                 metadata=dict(toolCall=tool,preToolHookResults=[pre]*count), generic=dict(args=generic),
                 requestedInteraction=dict(permission=spec))

    def summary(permission,fired=f(4,"allow"),count=1):
        meta=f(4,f(1,call)+f(2,event["toolCall"]["name"]))+f(34,fired)*count
        blob=f(1,132)+f(4,9)+f(5,meta)+f(56,f(21,permission))+f(140,b"")
        return f(4,trajectory)+f(8,f(1,blob)+f(2,6))

    def host(method,payload):
        if method=="GetConversationMetadata":
            assert payload==dict(conversationId=sid)
            return dict(trajectoryId=trajectory,numSteps=7,metadata=dict(rootConversationId=sid))
        if method=="GetCascadeTrajectorySteps":
            assert payload==dict(cascadeId=sid,stepOffset=6,disableRehydration=True)
            return dict(steps=[row])
        assert method=="HandleCascadeUserInteraction"
        permission=payload["interaction"]["permission"]
        assert payload==dict(cascadeId=sid,interaction=dict(trajectoryId=trajectory,stepIndex=6,
                                                            permission=permission))
        receipts.append(permission)
        return {}

    w.native=host
    w.pending_summary=lambda _: raw

    def restart():
        w.native_approvals=w.NativeApprovals("",w.field,state,w.edit_root,w.native_command_scope,
                                            w.directory_scope,w.read_scope)

    def read(**changes):
        body=dict(session_id=sid,include_host_lifetime=True,include_approval_scopes=True,
                  include_native_command=True)
        body.update(changes)
        return w.dispatch(dict(op="read",body=body)).get("approval")

    def decide(card,choice,**changes):
        body={k:card[k] for k in w.REF}
        body.update(choice=choice,**changes)
        return w.dispatch(dict(op="decide",body=body))

    def negotiated():
        card=read()
        assert card and card["host_managed"] and card["expires_at_ms"]==0
        assert set(card)=={*w.REF,"host_managed","expires_at_ms","details"}
        assert not read(include_host_lifetime=False) and not read(include_approval_scopes=False)
        assert not read(include_approval_scopes=1)
        assert read()==card
        return card

    path=texts/"note.txt"
    path.write_text("not sent to the client")
    read_args=dict(Path=str(path))
    assert not configure({})["session_read_root"]
    assert start("read_file",read_args)=={}
    assert not list(state.glob("readonly-*"))
    for extra in (dict(session_read_identity="stale"),dict(edit_root=str(texts)),
                  dict(session_write_root=str(texts/"nested")),dict(session_write_root=str(base))):
        assert not configure(dict(read_grant,**extra))["session_read_root"]
    assert configure(read_grant)["session_read_root"]==str(texts)
    w.atomic(w.submission(sid),dict(hash=w.hashlib.sha256(b"remote").hexdigest(), base="4", at=w.time.time()))
    assert hook(lastUserInput="remote")=={}
    assert hook(lastUserInput="")=={}
    assert not list(state.glob("readonly-*"))
    w.submission(sid).unlink()
    link=texts/"alias.txt"
    link.symlink_to(path)
    for bad in (link, texts/"other.txt",texts/".hidden.txt",texts/"source.py",texts/"nested"/"n.txt"):
        assert start("read_file",dict(Path=str(bad)))=={}
    assert start("read_file",dict(read_args,StartLine=2))=={}
    assert not list(state.glob("readonly-*"))
    assert start("read_file",read_args)=={}
    marker,=state.glob("readonly-*")
    assert marker.stat().st_size==0
    for wrong in (None,str(path),str(base),str(texts)+"/*",str(work)):
        waiting({},wrong,(ONCE,SESSION))
        assert not read()
    for filters in ((),(ONCE,),(SESSION,)):
        waiting({},str(texts),filters)
        assert not read()
    waiting({},str(texts),(ONCE,SESSION))
    card=negotiated()
    assert card["details"]==dict(operation="read",target_kind="file",target=str(path),content="",
                                 negative="decline",directory_access="read",session_directory=str(texts))
    assert "not sent" not in json.dumps(card) and call not in json.dumps(card)
    for choice in ("persistent","session","always"):
        assert decide(card,choice)==STALE
    assert decide(card,"directory_session",session_directory=str(base))==STALE
    for change in (dict(suggestedPersistPattern=str(path)),dict(triggerSource={"type":"TYPE_FORCE_ASK_HOOK"}),
                   dict(persistMatchesConversation=True),dict(onceCoversTask=True),
                   dict(approvalScopeFilter=[ONCE]),dict(resource=dict(action="write_file",target=str(path)))):
        with patch.dict(spec,change):
            assert not read()
    for extra in (f(8,b"\x01"),f(9,1),f(10,1),f(11,b""),f(12,b""),f(13,"test")):
        with patch.object(w,"pending_summary",return_value=summary(policy+extra)):
            assert not read()
    card=read()
    path.write_text("changed locally")
    assert decide(card,"directory_session")==STALE and not read() and not receipts
    assert start("read_file",read_args)=={}
    waiting({},str(texts),(ONCE,SESSION))
    old=read()
    restart()
    card=read()
    assert old!=card and decide(old,"directory_session")==STALE
    assert decide(card,"directory_session") is True
    assert receipts.pop()==dict(allow=True,scope=SESSION,persistGrants=dict(allow=[f"read_file({texts})"]))
    assert decide(card,"directory_session")==STALE and not read()
    for choice in ("once","deny"):
        assert start("read_file",read_args)=={}
        waiting({},str(texts),(ONCE,SESSION))
        assert decide(read(),choice) is True
        assert receipts.pop()==dict(allow=choice=="once",scope=ONCE)

    # Desktop 2.43.1 default read card. The editable target starts at the
    # single file. Only the independently pinned directory may be offered.
    title = "Analyzing note.txt"
    assert start("read_file",read_args)=={}
    waiting({},description=title)
    card=negotiated()
    assert card["details"]["session_directory"]==str(texts)
    assert "persistent_rule" not in card["details"] and decide(card,"persistent")==STALE
    persistent=dict(read_grant,persistent_read=True)
    assert configure(persistent)["persistent_read"]
    assert not read() and decide(card,"persistent")==STALE  # cannot upgrade a live marker
    assert start("read_file",read_args)=={}
    waiting({},str(texts),(ONCE,SESSION),description=title)
    assert "persistent_rule" not in negotiated()["details"]
    waiting({},scopes=(ONCE,),description=title)
    assert not read()
    waiting({},description=title,count=2)
    card=negotiated()
    rule=f"read_file({path})"
    assert card["details"]["persistent_scope"]=="user" and card["details"]["persistent_rule"]==rule
    for changes in (dict(actionDescription="different"),dict(approvalScopeFilter=[ONCE]),
                    dict(approvalScopeFilter=[]),dict(suggestedPersistPattern=str(texts)),
                    dict(triggerSource=dict(type="TYPE_SECURE_MODE"))):
        with patch.dict(spec,changes):
            assert not read()
    for chain in ([dict(decision="allow")],[dict(decision="allow"),dict(decision="deny")],
                  [dict(decision="allow"),dict(decision="allow",modifiedInput={})]):
        with patch.dict(row["metadata"],preToolHookResults=chain):
            assert not read()
    with patch.object(w,"pending_summary",return_value=summary(policy,f(4,"deny"),2)):
        assert not read()
    card=negotiated()
    for changes in (dict(persistent_rule=rule),dict(directory_levels=1),dict(persistent_scope="user")):
        assert decide(card,"persistent",**changes)==STALE
    configure(read_grant)
    assert decide(card,"persistent")==STALE and not receipts
    configure(persistent)
    card=negotiated()
    assert decide(card,"persistent") is True
    assert receipts.pop()==dict(allow=True,scope="PERMISSION_SCOPE_GLOBAL",persistGrants=dict(allow=[rule]))
    assert decide(card,"persistent")==STALE and not read()
    assert start("read_file",read_args)=={}
    waiting({},description=title)
    card=read()
    path.write_text("new revision")
    assert decide(card,"persistent")==STALE and not receipts
    assert start("read_file",read_args)=={}
    waiting({},description=title)
    assert decide(negotiated(),"directory_session") is True
    assert receipts.pop()==dict(allow=True,scope=SESSION,persistGrants=dict(allow=[f"read_file({texts})"]))
    print("PASS editable read, explicit fixed scope, exact global read and multiple passive hooks")

    # Only a level relative to this exact host call may be selected on the
    # phone. Exercise a new source directory without registering any path.
    dynamic = configure({"dynamic_directories":True})
    assert dynamic["dynamic_read"] and dynamic["dynamic_write"]
    w.native_approvals=w.NativeApprovals("",w.field,state,w.edit_root,w.native_command_scope,
                                       w.directory_scope,w.read_scope,w.dynamic_directory)
    project=texts/"another"
    project.mkdir()
    sample=project/"代码.go"
    sample.write_text("fixture")
    assert start("read_file",dict(Path=str(sample)))=={}
    # Desktop 2.43.1 sends an editable Read proposal with no pattern and
    # no filter, including when a second passive plugin is installed.
    waiting({},description=title,count=2)
    current=negotiated()
    assert current["details"]["session_directory"]==str(project)
    assert "persistent_rule" not in current["details"]
    assert decide(current,"persistent")==STALE and not receipts
    with patch.dict(spec,actionDescription="changed"):
        assert not read()
    assert decide(current,"directory_session",directory_levels=1)==STALE and not receipts
    assert start("read_file",dict(Path=str(sample)))=={}
    waiting({},description=title,count=2)
    current=negotiated()
    assert decide(current,"directory_session",directory_levels=1) is True
    assert receipts.pop()==dict(allow=True,scope=SESSION,persistGrants=dict(allow=[f"read_file({texts})"]))
    assert decide(current,"directory_session",directory_levels=1)==STALE
    assert start("read_file",dict(Path=str(sample)))=={}
    waiting({},str(project),(ONCE,SESSION))
    current=read()
    assert current and current["details"]["session_directory"]==str(project)
    assert not read(include_approval_scopes=False)
    for n in (True, -1, 10000, 1.2):
        assert decide(current,"directory_session",directory_levels=n)==STALE
    assert decide(current,"once",directory_levels=1)==STALE
    assert decide(current,"directory_session",session_directory=str(texts))==STALE
    assert not receipts
    assert decide(current,"directory_session",directory_levels=1) is True
    assert receipts.pop()==dict(allow=True,scope=SESSION,persistGrants=dict(allow=[f"read_file({texts})"]))
    assert decide(current,"directory_session",directory_levels=1)==STALE
    print("PASS dynamic read, sibling selection rejected, parent scope and one decision")

    line="/usr/bin/printf fixture"
    prefix="/usr/bin/printf"
    original=dict(CommandLine=line,WaitMsBeforeAsync=1000,BypassSandbox=True)
    for cfg in ({},commands,dict(commands,session_approvals=True),dict(single,native_command=False),
                dict(commands,outside_sandbox=1),dict(commands,outside_sandbox="true")):
        assert not configure(cfg)["outside_sandbox"]
        assert start("run_command",original)=={}
    assert configure(single)["outside_sandbox"]
    gate=start("run_command",original)
    assert gate=={}
    waiting(gate)
    card=negotiated()
    assert not read(include_native_command=False)
    assert card["details"]==dict(operation="command",target_kind="project",target="project",
                                 content=line,negative="decline",outside_sandbox=True)
    for choice in ("session","directory_session","persistent"):
        assert decide(card,choice)==STALE
    assert decide(card,"once") is True
    assert receipts.pop()==dict(allow=True,scope=ONCE)
    assert decide(card,"once")==STALE
    gate=start("run_command",original)
    waiting(gate)
    card=read()
    assert not configure(both).get("persistent_approvals")
    assert decide(card,"once")==STALE and not read()
    # A previous mobile submission disqualifies the outside request even if
    # the last user input is now different. Both tools retain their own native permission checks.
    w.atomic(w.submission(sid),dict(hash=w.hashlib.sha256(b"remote").hexdigest(), base="4", at=w.time.time()))
    assert start("run_command",original)=={} and hook(lastUserInput="remote")=={}
    assert start("run_command",dict(CommandLine=line,WaitMsBeforeAsync=1000))=={}
    w.submission(sid).unlink()
    for changes in (dict(BypassSandbox="true"),dict(BypassSandbox=1),dict(IsDaemon=True),
                    dict(CommandLine=line+"\nother"),dict(Cwd=str(base))):
        assert start("run_command",dict(original,**changes))=={}
    assert start("run_command",original)=={}
    assert hook(lastUserInput="")=={}
    assert hook(workspacePaths=[str(work),str(base)])=={}
    for bad in (None,"*","regex:.*","/usr/bin/print","printf",prefix+" ",line+" other",prefix+"(*)"):
        waiting({},bad,(ONCE,SESSION))
        assert not read()
    for scopes in ((),(ONCE,)):
        waiting({},prefix,scopes)
        card=negotiated()
        assert card["details"]["outside_sandbox"] and "session_rule" not in card["details"]
        assert decide(card,"session")==STALE and decide(card,"persistent")==STALE
    waiting({},prefix,(SESSION,))
    assert not read()
    waiting({},prefix,(ONCE,SESSION))
    card=negotiated()
    assert card["details"]==dict(operation="command",target_kind="project",target="project",
                                 content=line,negative="decline",outside_sandbox=True,allow_session=True,
                                 session_rule=prefix)
    assert decide(card,"persistent")==STALE and decide(card,"session",session_rule=line)==STALE
    for changes in (dict(approvalScopeFilter=[ONCE]),dict(suggestedPersistPattern=line),
                    dict(triggerSource={"type":"TYPE_SECURE_MODE"}),dict(persistMatchesConversation=True),
                    dict(onceCoversTask=True),dict(workflowCall={}),dict(shellName="other")):
        with patch.dict(spec,changes):
            assert not read()
    for value in (False,True,0,1,"1","false","True"):
        with patch.dict(row["generic"]["args"],BypassSandbox=value):
            assert not read()
    with patch.dict(tool,argumentsJson=json.dumps(dict(original,BypassSandbox="true"))):
        assert not read()
    with patch.dict(row["metadata"],modifiedToolCall={}):
        assert not read()
    card=read()
    configure(single)
    assert decide(card,"session")==STALE and not read() and not receipts
    configure(both)
    old=read()
    restart()
    card=read()
    assert old!=card and decide(old,"session")==STALE and not receipts
    barrier=threading.Barrier(2)
    def concurrent(method,payload):
        response=host(method,payload)
        if method=="GetCascadeTrajectorySteps":
            barrier.wait(5)
        return response
    with patch.object(w,"native",concurrent),ThreadPoolExecutor(2) as pool:
        results=list(pool.map(lambda choice:decide(card,choice),("once","session")))
    assert results.count(True)==results.count(STALE)==1 and len(receipts)==1
    expected=dict(allow=True,scope=SESSION,persistGrants=dict(allow=[f"command({prefix})"]))
    assert receipts.pop() in (expected,dict(allow=True,scope=ONCE))
    restart()
    assert decide(card,"session")==STALE and not read()
    assert start("run_command",original)=={}
    waiting({},prefix,(ONCE,SESSION))
    card=read()
    def lost(method,payload):
        result=host(method,payload)
        if method=="HandleCascadeUserInteraction":
            raise TimeoutError()
        return result
    with patch.object(w,"native",lost):
        try:
            decide(card,"session")
        except TimeoutError:
            pass
        else:
            raise AssertionError("lost receipt accepted")
    restart()
    assert receipts==[expected] and not read() and decide(card,"session")==STALE
    print("PASS synthetic AGY read directory, explicit outside command and scoped prefix with stale and concurrent decisions")

    # Generic.args represents IsDaemon as a string but the raw request and
    # hook use booleans. A one-time-only filter always wins over a suggestion.
    receipts.clear()
    foreground=dict(original,IsDaemon=False)
    assert start("run_command",foreground)=={}
    waiting({},prefix,(ONCE,),description="Print test token")
    assert "session_rule" not in negotiated()["details"]
    waiting({},prefix,description="Print test token",count=2)
    assert negotiated()["details"]["session_rule"]==prefix
    for bad in (False,True,"true","False","0",0):
        with patch.dict(row["generic"]["args"],IsDaemon=bad):
            assert not read()
    with patch.dict(tool,argumentsJson=json.dumps(dict(original,IsDaemon="false"))):
        assert not read()
    with patch.dict(spec,actionDescription="changed"):
        assert not read()
    with patch.dict(row["metadata"],preToolHookResults=[dict(decision="allow")]):
        assert not read()
    assert decide(negotiated(),"session") is True
    assert receipts==[expected]
    print("PASS unfiltered foreground command, matching passive results and literal prefix")
