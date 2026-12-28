"""Run TestAndroidLab with one fully synthetic, text-only AGY conversation.

No installed agent, account, project, external relay, ADB or daemon is used.
Run from the repository root. Set up the Go toolchain as for existing tests.
The parent can place an empty 'stop' next to invite.png to close the fixture.
"""
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time

sys.path.insert(0, str(Path(__file__).resolve().parents[1]/"scopes"))
from scope import REPO, PLUGIN, VERSION, field, uid

TITLE = "AGY 中途引导验收"
ASK = "请按我的补充说明调整总结。"
PARTIAL = "这是隔离测试中的一段回复，正在等待补充说明。"
ACK = "W41_ACK"
HINT = "W41_HINT"


def stop(child):
    if child.poll() is None:
        child.terminate()
        child.wait(10)


def create(home, stack):
    sid, project, execution, trajectory = uid(), uid(), uid(), uid()
    root, plugin = home/"tapit/agy", home/"plugin"
    library = plugin/"sidecars/link"
    source = home/".gemini/antigravity"
    logs = source/"brain"/sid/".system_generated/logs"
    for path in (root, library, logs, source/"conversations", home/"bin"):
        path.mkdir(parents=True, mode=0o700)
    (root/"owner").write_text(uid())
    (root/"enabled").write_text(sid)
    (root/"scope.json").write_text("{}")
    (home/"bin/agentapi").write_text("#!/bin/sh\nexit 1\n")
    (home/"bin/agentapi").chmod(0o700)
    env = dict(HOME=str(home),TMPDIR=str(home),PATH=str(home/"bin"))
    for f in PLUGIN.glob("*.py"):
        if f.name=="worker.py":
            code = f.read_text().replace("@@VERSION@@", VERSION)
            for key, value in dict(SESSION=sid,ROOT=str(root),WRITE_ROOT="",NATIVE_STOP=False).items():
                code = code.replace("@@"+key+"@@", repr(value))
            (library/f.name).write_text(code)
        else:
            shutil.copyfile(f, (plugin if f.name=="hook.py" else library)/f.name)
    index = sqlite3.connect(source/"conversation_summaries.db")
    stack.callback(index.close)
    index.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,
        nesting_depth,killed,step_count,status,last_modified_time,not_fully_idle,raw_summary)""")
    index.execute("""INSERT INTO conversation_summaries VALUES(
        ?,'outside-of-project',?,'',0,0,2,'CASCADE_RUN_STATUS_RUNNING',1,1,?)""",
                  (sid,TITLE,field(4,trajectory)))
    index.commit()
    trace = sqlite3.connect(source/"conversations"/(sid+".db"))
    stack.callback(trace.close)
    trace.execute("CREATE TABLE steps(idx,step_type,status,step_payload,metadata)")
    trace.execute("INSERT INTO steps VALUES(0,14,3,NULL,?),(1,15,1,?,?)",
                  (field(3,4)+field(12,execution),field(20,field(1,PARTIAL)),field(3,2)+field(12,execution)))
    trace.commit()

    def entry(i, source, text):
        row = dict(step_index=i, type="USER_INPUT" if i%2==0 else "PLANNER_RESPONSE", source=source,
                   status="DONE", content=text if i%2 else "<USER_REQUEST>"+text+"</USER_REQUEST>")
        with (logs/"transcript.jsonl").open("a") as log:
            print(json.dumps(row),file=log)
    entry(0,"USER_EXPLICIT",ASK)
    worker = subprocess.Popen([sys.executable,"-IB","worker.py"],cwd=library,env=env,stdin=subprocess.DEVNULL)
    stack.callback(stop,worker)
    deadline = time.monotonic()+20
    while not (root/"bridge.sock").is_socket():
        assert worker.poll() is None and time.monotonic() < deadline
        time.sleep(.05)

    def request(op,**options):
        with socket.socket(socket.AF_UNIX) as peer:
            peer.settimeout(7)
            peer.connect(str(root/"bridge.sock"))
            peer.sendall(json.dumps(dict(op=op,body=dict(session_id=sid,**options))).encode()+b"\n")
            reply = json.loads(peer.makefile("rb").readline())
        assert reply.get("ok"),op
        return reply["data"]

    assert request("capabilities")["steer_bound"] is True
    assert request("list",agent="agy")["snapshot"]["sessions"][0]["title"]==TITLE
    assert request("read")["delta"]["state"]=="running"
    # Start just the hook interpreter in advance, with stdin held closed to
    # new data until an explicit hint arrives. No tool or shell is invoked.
    hook = subprocess.Popen([sys.executable,"-IB","hook.py","--steer"],cwd=plugin,env=env,
                            stdin=subprocess.PIPE,stdout=subprocess.PIPE)
    stack.callback(stop,hook)

    def apply():
        payload = dict(hookEventName="PostInvocation",conversationId=sid,rootConversationId=sid,
                       initialNumSteps=1,invocationNum=0)
        output,_ = hook.communicate(input=json.dumps(payload).encode(),timeout=5)
        result = json.loads(output)
        assert result.get("terminationBehavior")=="force_continue"
        step, = result["injectSteps"]
        value = step["userMessage"]
        entry(1,"MODEL",PARTIAL)
        entry(2,"SYSTEM_SDK",value)
        entry(3,"MODEL",ACK)
        trace.execute("UPDATE steps SET status=3 WHERE idx=1")
        trace.execute("INSERT INTO steps VALUES(2,14,3,NULL,?),(3,15,3,?,?)",
                      (field(3,6)+field(12,execution),field(20,field(1,ACK)),field(3,2)+field(12,execution)))
        trace.commit()
        index.execute("UPDATE conversation_summaries SET status='CASCADE_RUN_STATUS_IDLE',step_count=4,not_fully_idle=0")
        index.commit()
        final = request("read")["delta"]
        assert final["state"]=="completed" and final["turn_id"]=="0" and final["text"]==ACK
        assert sum(v["text"]==value for v in request("history")["page"]["entries"] if v["step"]==2)==1
        print("HINT_CONSUMED count=1 turn=0 exact="+str(value==HINT),flush=True)
    return root/"steer-ready", request, apply


def run(home,stack,check):
    if not check:
        source = REPO/"mobile/app/native/emulator_test.go"
        template = source.read_text()
        assert template.count("labAgents()")==1
        test = template.replace('"tapit/internal/daemon"',
            '"tapit/internal/daemon"\n "tapit/internal/agents"\n "tapit/internal/agents/agy"')
        test = test.replace("labAgents()", 'agents.Registry{&agy.Adapter{Home:'+json.dumps(str(home/"tapit"))+'}}')
        (home/"emulator_test.go").write_text(test)
        overlay = home/"overlay.json"
        overlay.write_text(json.dumps(dict(Replace={str(source):str(home/"emulator_test.go")})))
        binary = home/"phone.test"
        subprocess.run(["go","test","-overlay",str(overlay),"-c","-o",str(binary),
                        "./mobile/app/native"],cwd=REPO,env=dict(os.environ,GOPROXY="off"),check=True)
    signal_file,request,apply = create(home, stack)
    if check:
        with ThreadPoolExecutor(1) as pool:
            task = pool.submit(request,"message.steer",turn_id="0",text=HINT)
            for _ in range(200):
                if signal_file.is_file():
                    break
                time.sleep(.01)
            apply()
            assert task.result()["steered"] is True
            assert request("message.steer",turn_id="0",text="late")["not_submitted"] is True
        return
    lab = home/"phone"
    child = subprocess.Popen([str(binary),"-test.v","-test.run","^TestAndroidLab$","-test.timeout","22m"],
        cwd=home,env=dict(HOME=str(home),TMPDIR=str(home),PATH="/usr/bin:/bin",
                          TAPIT_LAB_DIR=str(lab)),stdin=subprocess.DEVNULL)
    stack.callback(stop,child)
    used = announced = False
    while child.poll() is None:
        if not announced and (lab/"invite.png").exists():
            print("INVITE",lab/"invite.png","STOP",lab/"stop",flush=True)
            announced = True
        if not used and signal_file.exists():
            apply()
            used = True
        time.sleep(.05)
    assert child.returncode==0


if __name__=="__main__":
    if not __debug__ or not sys.flags.isolated or sys.argv[1:] not in ([],["--check"]):
        raise SystemExit("Use /usr/bin/python3 -IB android_steer.py [--check]")
    os.umask(0o077)
    def interrupted(*args):
        raise SystemExit(0)
    signal.signal(signal.SIGTERM,interrupted)
    with tempfile.TemporaryDirectory(prefix="agy41-",dir="/private/tmp") as tmp, ExitStack() as stack:
        run(Path(tmp),stack,bool(sys.argv[1:]))
