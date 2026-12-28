"""Private Unix IPC with real hook and handler code and a synthetic host."""
from concurrent.futures import ThreadPoolExecutor
import io
import json
import os
from pathlib import Path
import socket
import sqlite3
import sys
import tempfile
import threading
import time
import uuid
from unittest.mock import patch


def uid():
    return str(uuid.uuid4())


plugin = Path(__file__).resolve().parents[1] / "plugin"
with tempfile.TemporaryDirectory() as folder:
    root = Path(folder).resolve()
    scope = root/"scope.json"
    sid = uid()
    work = root/"work"
    work.mkdir()
    code = (plugin/"worker.py").read_text()
    for key, value in dict(SESSION=sid, ROOT=str(root), WRITE_ROOT=str(work), NATIVE_STOP=False).items():
        code = code.replace("@@"+key+"@@", repr(value))
    (root/"worker.py").write_text(code)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w
    from bridge_ipc import UnixServer

    w.SOURCE = root
    w.current = lambda _: ("23", "running", 24, "a visible fragment")
    w.pending_summary = lambda _: None
    w.native = lambda *args: (_ for _ in ()).throw(AssertionError("no native RPC"))
    (root/"owner").write_text(uid())
    (root/"enabled").write_text(sid)
    scope.write_text("{}")
    target = work/"demo.txt"
    target.write_text("original")
    hook = {"__file__": str(root/"testhook.py")}
    source = (plugin/"hook.py").read_text().split("try:\n    print(json.dumps(handle()))")[0]
    exec(compile(source, "synthetic_hook", "exec"), hook)
    write = dict(Path=str(target), Content="new text")

    def rpc(op, **body):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as client:
            client.settimeout(2)
            client.connect(str(w.SOCKET))
            client.sendall(json.dumps(dict(op=op, body=body)).encode()+b"\n")
            with client.makefile("rb") as reader:
                return json.loads(reader.readline())

    def observe(name, args, **extra):
        event = dict(hookEventName="PreToolUse", conversationId=sid, rootConversationId=sid, stepIdx=25,
                     cwd=str(work),workspacePaths=[str(work)],lastUserInput="phone",
                     toolCall=dict(id=uid(),name=name,args=args))
        with patch.object(sys,"stdin",io.StringIO(json.dumps(dict(event,**extra)))):
            assert hook["handle"]()=={}

    # No pre-tool user decision, regardless of origin, supported shape,
    # desktop permission preset, link availability or local failures.
    tools = (
        ("write_file",dict(write, Overwrite=True)),("write_file",dict(write, Append=True)),
        ("write_to_file",dict(write)),("edit_file",dict(Path=str(target),Target="original",Replacement="new")),
        ("read_file",dict(Path=str(target))),("run_command",dict(CommandLine="echo demo",WaitMsBeforeAsync=10)),
        ("run_command",dict(CommandLine="echo demo",BypassSandbox=True)),
        ("run_command",dict(CommandLine="not a single command && demo")),
        ("search_web",dict(Query="test")),("read_url_content",dict(URL="https://example.invalid")),
        ("ask_question",{}),("unknown_tool",{}),("unknown_tool",None))
    w.submissions.record(sid,"phone","23")
    for name,args in tools:
        observe(name,args)
        observe(name,args,lastUserInput="desktop")
        observe(name,args,conversationId=uid())
        observe(name,args,rootConversationId=uid())
    for failure in (TimeoutError(), OSError(), ValueError(), sqlite3.OperationalError("locked")):
        with patch.dict(hook,notify=lambda *a: (_ for _ in ()).throw(failure)):
            observe("write_file",write)
    with patch.object(sys,"stdin",io.StringIO("{invalid")):
        assert hook["handle"]()=={}
    assert target.read_text()=="original" and not list(root.glob("decided-*"))
    with sqlite3.connect(root/"conversation_summaries.db") as db:
        db.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,status,
            step_count,not_fully_idle,last_modified_time,raw_summary,nesting_depth,source,killed)""")
        db.execute("INSERT INTO conversation_summaries VALUES(?,NULL,'CASCADE_RUN_STATUS_RUNNING',3,1,1,NULL,0,'',0)",(sid,))
    st=work.stat()
    with ThreadPoolExecutor(max_workers=4) as clients, UnixServer(w.SOCKET,w.Bridge) as server:
        runner=threading.Thread(target=server.serve_forever,kwargs=dict(poll_interval=.01),daemon=True)
        runner.start()
        try:
            for native in (False,True):
                scope.write_text(json.dumps(dict(command_root=str(work),command_identity=f"{st.st_dev}:{st.st_ino}",
                                                 native_command=native)))
                for mode,tag in (("review",1), ("auto",6), ("turbo",3)):
                    raw = b"\x22\x24"+sid.encode()+b"\x7a\x03\x98\x01"+bytes([tag])
                    with sqlite3.connect(root/"conversation_summaries.db") as db:
                        db.execute("UPDATE conversation_summaries SET raw_summary=?", (raw,))
                    assert rpc("permission.read",session_id=sid)["data"]["preset"]["mode"]==mode
                    for name,args in tools:
                        observe(name,args)
                    res=rpc("read",session_id=sid,include_host_lifetime=True,include_native_command=True)
                    assert res["ok"] and set(res["data"])=={"delta"}
                    caps=rpc("capabilities")["data"]
                    assert caps["commands"]==native and not caps["hook_pending"]
            assert not rpc("hook.wait",session_id=sid)["ok"]
            assert rpc("decide",session_id=sid,turn_id="23",choice="once")["data"]=={"unavailable":True}
            assert not list(root.glob("decided-*"))
            w.submission(sid).unlink()
            entered, release = threading.Event(),threading.Event()
            calls = []
            def parked(*a, **kw):
                calls.append(a)
                entered.set()
                return release.wait(3)
            with patch.object(w,"current",return_value=("23","completed",24,"hello")), patch.object(w,"send",parked):
                pending=clients.submit(rpc,"send",session_id=sid,text="first")
                try:
                    assert entered.wait(1)
                    assert rpc("send",session_id=sid,text="late")==dict(ok=False,data=dict(busy=True))
                    assert rpc("read",session_id=sid)["data"]["delta"]["text"]=="hello"
                    assert not pending.done()
                finally:
                    release.set()
                assert pending.result(timeout=2)["ok"] and len(calls)==1
        finally:
            server.shutdown()
            runner.join(2)
    print("PASS only passive observations across supported, unknown, network, remote, idle, busy and offline calls")
