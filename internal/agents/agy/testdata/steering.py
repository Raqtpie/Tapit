"""Isolated Link, SQLite, Unix invocation hook and mid-turn rendezvous."""
from concurrent.futures import ThreadPoolExecutor
import json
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


def uid():
    return str(uuid.uuid4())


plugin = Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as tmp:
    home = Path(tmp).resolve()
    root, sid, pid, trajectory = home/"link", uid(), uid(), uid()
    source, lib = home/".gemini/antigravity", root/"sidecars/link"
    lib.mkdir(parents=True)
    root.chmod(0o700)
    (source/"conversations").mkdir(parents=True)
    for f in plugin.glob("*.py"):
        if f.name == "worker.py":
            code = f.read_text()
            for key, value in dict(SESSION="projects", ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
                code = code.replace("@@"+key+"@@", repr(value))
            (lib/f.name).write_text(code)
        else:
            shutil.copyfile(f, (root if f.name=="hook.py" else lib)/f.name)
    sys.path.insert(0,str(lib))
    import worker as w
    w.SOURCE = source
    (root/"owner").write_text(uid())
    (root/"enabled").write_text("projects")
    (root/"scope.json").write_text(json.dumps(dict(projects=[dict(id=pid, name="project")])))
    initial = b"\x22\x24"+trajectory.encode()
    with sqlite3.connect(source/"conversation_summaries.db") as db:
        db.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,source,
            nesting_depth,killed,step_count,status,not_fully_idle,raw_summary)""")
        db.execute("INSERT INTO conversation_summaries VALUES(?,?,'',0,0,4,'CASCADE_RUN_STATUS_RUNNING',1,?)",
                   (sid,pid,initial))
    with sqlite3.connect(source/"conversations"/(sid+".db")) as trace:
        trace.execute("CREATE TABLE steps(idx,step_type,status,step_payload,metadata)")
        original = b"\x18\x04\x62\x24"+uid().encode()
        trace.execute("INSERT INTO steps VALUES(0,14,3,NULL,NULL),(1,15,3,NULL,NULL),(2,14,3,NULL,?),(3,15,1,NULL,NULL)",(original,))

    def steer(**changes):
        body = dict(session_id=sid, turn_id="2", text="  原文\n第二行  ")
        body.update(changes)
        with socket.socket(socket.AF_UNIX) as peer:
            peer.settimeout(8)
            peer.connect(str(w.SOCKET))
            peer.sendall(json.dumps(dict(op="message.steer",body=body)).encode()+b"\n")
            reply = json.loads(peer.makefile("rb").readline())
        assert reply.get("ok")
        return reply["data"]

    def hook(phase, **kw):
        payload = dict(conversationId=sid,rootConversationId=sid,hookEventName=phase,
                       initialNumSteps=3,invocationNum=2)
        payload.update(kw)
        process = subprocess.run([sys.executable,"-IB","hook.py","--steer"],cwd=root,timeout=4,check=True,
                                 env=dict(HOME=str(home),PATH="/usr/bin:/bin"),capture_output=True,
                                 input=json.dumps(payload).encode())
        assert not process.stderr
        return json.loads(process.stdout)

    def ready():
        for _ in range(200):
            if w.hints.ready.exists():
                return
            time.sleep(.01)
        raise AssertionError("not armed")

    denied = {"not_submitted":True}
    with w.UnixServer(w.SOCKET,w.Bridge) as server, ThreadPoolExecutor(max_workers=2) as pool:
        thread = threading.Thread(target=server.serve_forever,kwargs=dict(poll_interval=.02),daemon=True)
        thread.start()
        try:
            for values in (dict(turn_id="1"),dict(text=" /hello"),dict(text=" \n"),dict(model="unsafe"),dict(session_id=uid())):
                assert steer(**values)==denied
            assert not w.hints.ready.exists()
            assert hook("PostInvocation",rootConversationId=uid())=={}
            for phase in ("PreInvocation","PostInvocation"):
                hint = "  原文\n第二行  "
                if phase=="PostInvocation":
                    hint += "\n\n[Tapit attachments]\n" + str(home/"Tapit"/"uploads"/("a"*32)/"data"/"图 1.png")
                pending = pool.submit(steer, text=hint)
                ready()
                assert steer()==denied
                # Validate rejected hooks directly so starting unrelated
                # interpreters under load doesn't consume the 4s handoff.
                for foreign, index in ((uid(),3),(sid,1)):
                    data = dict(session_id=foreign,phase=phase,initial=index,invocation=2)
                    assert not w.hints.handoff(data,w.steer_binding,w.submissions.record,None,None)
                expected = dict(injectSteps=[dict(userMessage=hint)])
                if phase=="PostInvocation":
                    expected["terminationBehavior"]="force_continue"
                assert hook(phase)==expected
                assert pending.result(2)==dict(steered=True,phase=phase,invocation=2)
                assert not w.hints.ready.exists() and hook(phase)=={}
                marker = w.submissions.read(sid)
                assert marker["steering"] and marker["base"]=="2"
                assert not w.submissions.active(sid,marker,"2","completed",4)
            # A disconnected requester cannot leave a hint for the next invocation.
            peer = socket.socket(socket.AF_UNIX)
            peer.connect(str(w.SOCKET))
            payload = dict(op="message.steer",body=dict(session_id=sid,turn_id="2",text="not delivered"))
            peer.sendall(json.dumps(payload).encode()+b"\n")
            ready()
            peer.close()
            assert hook("PostInvocation")=={}
            assert steer()==denied and not w.hints.ready.exists()
            assert hook("PreInvocation")=={}
            pending = pool.submit(steer)
            ready()
            db.execute("UPDATE conversation_summaries SET raw_summary=?",(b"\x22\x24"+uid().encode(),))
            db.commit()
            assert hook("PostInvocation")=={}
            assert pending.result(5)==denied
            db.execute("UPDATE conversation_summaries SET raw_summary=?",(initial+b"\x42\x01a",))
            db.commit()
            assert steer()==denied
            # An SDK user message keeps the physical USER_INPUT identity
            # only if it cannot be linked to the same explicit execution.
            sdk = b"\x18\x06"+original[2:]
            trace.execute("INSERT INTO steps VALUES(4,14,3,NULL,?),(5,15,1,NULL,NULL)",(sdk,))
            trace.commit()
            assert w.current(sid)[0]=="2"
            assert w.turn_input(trace)[0]==2
            for suspect in (None,b"\x18\x06\x62\x24"+uid().encode(),sdk+b"\x18\x06", b"\x18\x04"+original[2:]):
                trace.execute("UPDATE steps SET metadata=? WHERE idx=4",(suspect,))
                trace.commit()
                assert w.current(sid)[0]=="4"
            print("PASS active-execution user messages, invocation identity and no replay after disconnect, expiry or approval wait")
        finally:
            server.shutdown()
            thread.join(2)
