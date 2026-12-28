"""Real local Unix Link + hooks. All AGY input, RPCs, commands and files are synthetic."""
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


def envelope(value):
    raw = value.encode()
    assert len(raw) < 120
    return b"\xa2\x01"+bytes([len(raw)+2, 10, len(raw)])+raw


plugin = Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as tmp:
    home = Path(tmp).resolve()
    root, source, workspace = home/"link", home/".gemini/antigravity", home/"project one"
    lib = root/"sidecars/link"
    sid, project = uid(), uid()
    logs = source/"brain"/sid/".system_generated/logs"
    descriptors = source.parent/"config/projects"
    for p in (lib, workspace, logs, descriptors, source/"conversations"):
        p.mkdir(parents=True)
    root.chmod(0o700)
    for file in plugin.glob("*.py"):
        if file.name == "worker.py":
            script = file.read_text()
            for name, value in dict(SESSION="projects", ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
                script = script.replace("@@"+name+"@@", repr(value))
            (lib/file.name).write_text(script)
        else:
            shutil.copyfile(file, (root if file.name=="hook.py" else lib)/file.name)
    sys.path[:0] = [str(lib), str(Path(__file__).resolve().parent/"probes")]
    import worker as w
    import telemetry as t
    from stream_probe import sample, summarize
    w.SOURCE = source
    (root/"enabled").write_text("projects")
    (root/"owner").write_text(uid())
    config = root/"scope.json"
    scope = dict(projects=[dict(id=project, name="demo", can_create=False)])
    config.write_text(json.dumps(scope))
    uri = workspace.as_uri()
    descriptor = descriptors/(project+".json")
    item = dict(id=project, name="demo", projectResources=dict(resources=[dict(gitFolder=dict(folderUri=uri))]))
    descriptor.write_text(json.dumps(item))
    log = logs/"transcript.jsonl"
    index = sqlite3.connect(source/"conversation_summaries.db")
    trace = sqlite3.connect(source/"conversations"/(sid+".db"))
    for conn in (index,trace):
        assert conn.execute("PRAGMA journal_mode=WAL").fetchone()[0] == "wal"
        conn.execute("PRAGMA wal_autocheckpoint=0")
    index.execute("""CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY,project_id,title,
        nesting_depth,parent_conversation_id,source,killed,step_count,status,last_modified_time,
        not_fully_idle,workspace_uris,raw_summary)""")
    index.execute("INSERT INTO conversation_summaries VALUES(?,?,'chat',0,'','',0,2,'CASCADE_RUN_STATUS_RUNNING',1,1,?,NULL)",
                  (sid,project,json.dumps([uri])))
    index.commit()
    trace.execute("CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_type,status,step_payload)")
    trace.execute("INSERT INTO steps VALUES(0,14,3,NULL),(1,15,1,?)", (envelope("hello"),))
    trace.commit()

    def lookup(op, **options):
        return w.dispatch(dict(op=op,body=dict(session_id=sid,**options)))

    def snapshot():
        return lookup("session.steps.read",turn_id="0")["timeline"]["steps"]

    def rpc(name, payload):
        assert name == "GetCascadeTrajectorySteps"
        assert payload == dict(cascadeId=sid, stepOffset=1, disableRehydration=True)
        return dict(steps=[dict(plannerResponse=dict(response="hello world!",thinking="DO_NOT_SEND"),
                                metadata=dict(internalKey="DO_NOT_SEND"))])

    w.native = rpc
    assert w.dispatch(dict(op="capabilities"))["read_changes"]
    assert snapshot() == []
    assert lookup("session.context.read") is None
    assert lookup("session.changes.read",scope="turn",turn_id="0") is None
    baseline = lookup("read", include_question=True)["delta"]
    assert baseline["text"] == "hello"
    with patch.object(w,"db",side_effect=AssertionError("unchanged snapshot reopened SQLite")):
        started = time.perf_counter()
        for _ in range(200):
            assert lookup("read", include_question=True)["delta"] == baseline
        elapsed = time.perf_counter()-started
    trace.execute("UPDATE steps SET step_payload=? WHERE idx=1", (envelope("hello world"),))
    trace.commit()
    assert lookup("read",turn_id="0",step=1,offset=5)["delta"]["text"] == " world"
    trace.execute("PRAGMA wal_checkpoint(TRUNCATE)")
    assert lookup("read")["delta"]["text"] == "hello world"
    print("PASS WAL updates, checkpoint and 200 unchanged polls with zero SQL (%.3f ms/read)" % (elapsed*5))

    def append(*rows):
        with log.open("a") as dest:
            for row in rows:
                print(json.dumps(row), file=dest)

    def basic(i, kind, **rest):
        return dict(type=kind,step_index=i,status="DONE",**rest)

    calls = [
        dict(name="run_command",args=dict(CommandLine="git status --short",toolSummary="DO_NOT_SEND")),
        dict(name="edit_file",args=dict(Path=json.dumps(str(workspace/"App.tsx")), Replacement="DO_NOT_SEND")),
        dict(name="read_file",args=dict(Path=str(workspace/".env"))),
        dict(name="write_file",args=dict(Path=str(home/"outside.md"))),
        dict(name="write_file",args=dict(Path=str(workspace/"denied.txt"))),
    ]
    first = basic(0,"USER_INPUT",content="DO_NOT_SEND")
    planner = basic(1,"PLANNER_RESPONSE",thinking="DO_NOT_SEND",tool_calls=calls,
                    input_tokens=807,cache_read_tokens=128,output_tokens=31)
    append(first,planner)
    assert lookup("session.context.read") == dict(context=dict(session_id=sid,used_tokens=966))
    with patch.object(t,"open_snapshot",side_effect=AssertionError("unchanged transcript reopened")):
        assert snapshot() == []
        assert lookup("session.context.read")["context"]["used_tokens"] == 966
    assert lookup("session.steps.read",turn_id="99") is None
    assert lookup("session.changes.read",scope="workspace")["workspace"]["root"] == str(workspace)

    def trigger(phase, **extras):
        call = dict(hookEventName=phase,conversationId=sid,rootConversationId=sid,
                    stepIdx=2,toolCall=dict(id="PRIVATE-CALL",**calls[0]),
                    result=" M App.tsx",lastUserInput="DO_NOT_SEND")
        command = [sys.executable,"-IB","hook.py"] + (["--post"] if phase=="PostToolUse" else [])
        completed = subprocess.run(command,cwd=root,env=dict(HOME=str(home),PATH="/usr/bin:/bin"),
                                   input=json.dumps(dict(call,**extras)).encode(),capture_output=True,
                                   check=True,timeout=5)
        assert json.loads(completed.stdout) == {} and not completed.stderr

    with w.UnixServer(w.SOCKET,w.Bridge) as server:
        run = threading.Thread(target=server.serve_forever,kwargs=dict(poll_interval=.02),daemon=True)
        run.start()
        try:
            info = sample(w.SOCKET,sid)
            assert info["sqlite_chars"] == 11 and info["lengths"]["response"] == dict(chars=12,aligned=True)
            assert "DO_NOT_SEND" not in json.dumps(info) and "hello" not in json.dumps(info)
            assert summarize([(0,info)],0)["ls"]["response"]["ahead"] == 1
            trigger("PreToolUse", rootConversationId=uid())
            trigger("PostToolUse")
            assert snapshot() == []
            trigger("PreToolUse")
            current, = snapshot()
            assert current["tool"] == "command" and current["status"] == "running"
            assert "summary" not in current and "duration_ms" not in current
            assert current["command"]=="git status --short" and "output" not in current
            time.sleep(.15)
            trigger("PostToolUse")
            done, = snapshot()
            assert done["status"] == "completed" and done["duration_ms"] >= 150
            assert done["step_id"] == current["step_id"]
            assert done["output"]==" M App.tsx" and "truncated" not in done
            assert all(k not in json.dumps(done) for k in ("PRIVATE", "DO_NOT_SEND"))
            trigger("PostToolUse",error="DO_NOT_SEND")
            assert snapshot() == [done]
        finally:
            server.shutdown()
            run.join(2)
    print("PASS pre/post hook subprocesses, stable live identity and duration, count-only RPC probe")

    append(basic(2,"GENERIC",content=" M App.tsx"),basic(3,"GENERIC",content="DO_NOT_SEND"),
           basic(4,"GENERIC"),basic(5,"GENERIC"),basic(6,"GENERIC",error="DO_NOT_SEND"))
    values = snapshot()
    assert values[0] == done and values[1]["summary"] == "App.tsx"
    assert "summary" not in values[2] and values[-1]["status"] == "failed"
    assert not any(k in json.dumps(values) for k in ("PRIVATE", "DO_NOT_SEND", str(home),".env"))
    page = lookup("session.changes.read",scope="turn",turn_id="0")["workspace"]
    assert page["paths"] == ["App.tsx"] and page["turn_id"] == "0"
    with log.open("ab") as stream:
        row = json.dumps(basic(7,"PLANNER_RESPONSE",thinking="DO_NOT_SEND",input_tokens=20,
                               cache_read_tokens=30,output_tokens=40,limit_tokens=500,
                               public_thinking_summary="检查代码"*100)).encode()
        stream.write(row[:20])
        stream.flush()
        assert lookup("session.context.read")["context"]["used_tokens"] == 966
        stream.write(row[20:]+b"\n")
    assert lookup("session.context.read") == dict(context=dict(session_id=sid,used_tokens=90,limit_tokens=500))
    assert len(snapshot()[-1]["summary"].encode()) == 480
    append(basic(8,"PLANNER_RESPONSE",input_tokens=True,cache_read_tokens=1,output_tokens=8,
                 public_thinking_summary="invalid\u202etext"))
    assert lookup("session.context.read") is None
    assert len(snapshot())==6
    for n in range(9,211,2):
        append(basic(n,"PLANNER_RESPONSE",tool_calls=[calls[1]]),basic(n+1,"GENERIC"))
    values = snapshot()
    assert len(values)==96 and all(b["sequence"] > a["sequence"] for a,b in zip(values,values[1:]))
    assert len(set(s["step_id"] for s in values)) == 96
    append(basic(211,"USER_INPUT"), basic(212,"PLANNER_RESPONSE",input_tokens=1,cache_read_tokens=2,output_tokens=3))
    trace.execute("INSERT INTO steps VALUES(211,14,3,NULL),(212,15,1,NULL)")
    trace.commit()
    assert lookup("session.steps.read",turn_id="0") is None
    assert lookup("session.steps.read",turn_id="211")["timeline"]["steps"] == []
    assert lookup("session.context.read")["context"]["used_tokens"] == 6
    assert lookup("session.changes.read",scope="turn",turn_id="211")["workspace"]["paths"]==[]
    log.rename(log.parent/"old")
    append(basic(211,"USER_INPUT"))
    assert lookup("session.context.read") is None
    log.unlink()
    log.symlink_to(log.parent/"old")
    assert lookup("session.context.read") is None
    print("PASS transcript tail, partial line, rotation, 96-step cap, token reset and observed workspace subset")

    descriptor.write_text(json.dumps(dict(item,archived=True)))
    assert lookup("session.changes.read",scope="branch") is None
    descriptor.write_text(json.dumps(item))
    index.execute("UPDATE conversation_summaries SET workspace_uris=?", (json.dumps([home.as_uri()]),))
    index.commit()
    assert lookup("session.changes.read",scope="workspace") is None
    index.execute("UPDATE conversation_summaries SET project_id=?", (uid(),))
    index.commit()
    for op in ("read","session.context.read","session.steps.read","diagnostic.sample","session.changes.read"):
        try:
            lookup(op)
        except ValueError:
            pass
        else:
            raise AssertionError("revoked access to "+op)
    trace.close()
    index.close()
    print("PASS foreign project, symlink transcript, archived and mismatched workspace fail closed")

    # Only command displays and visible completed results. Nothing below
    # opens a tool file or runs a command.
    def tool_result(name,args,content,**change):
        stream=t.Transcript()
        stream.ingest(basic(0,"USER_INPUT"),"0")
        stream.ingest(basic(1,"PLANNER_RESPONSE",tool_calls=[dict(name=name,args=args)],thinking="PRIVATE"),"0")
        stream.ingest(dict(basic(2,"GENERIC",content=content),**change),"0")
        return stream.steps[2]
    code="def add(a, b):\n    return a + b\n"
    read=dict(Path=json.dumps(str(workspace/"sample.py")))
    command=dict(CommandLine=json.dumps("go test ./..."))
    assert tool_result("read_file",read,code)["output"]==code
    assert tool_result("run_command",command,"ok")["command"]=="go test ./..."
    long_text="    输出结果\n"*700
    row=tool_result("run_command",command,long_text)
    assert row["truncated"] and 4088 <= len(row["output"].encode())<=4096
    # Local Link samples only designated fields. The Go adapter owns the
    # display policy before these samples can be sent to a phone.
    sha="0123456789abcdef"*2+"01234567"
    line="git -C /tmp/project log -1 "+sha
    output="/tmp/project/src/tokenizer.py:123\nINFO token count 25\ncommit "+sha
    row=tool_result("run_command",dict(CommandLine=line,extra="PRIVATE"),output)
    assert row["command"]==line and row["output"]==output and "PRIVATE" not in json.dumps(row)
    row=tool_result("read_file",dict(Path=str(workspace/sha/"auth"/"token.py")),output)
    assert row["summary"]=="token.py" and row["output"]==output
    assert t.public_summary(dict(public_thinking_summary=output.splitlines()[0]))==output.splitlines()[0]
    assert not t.public_summary(dict(thinking=output))
    for name in (".env.local", ".ssh/file.py", "id_ed25519", "credentials.json", "auth.json", "token.txt", "key.pem", "archive.db", "secrets.txt"):
        row=tool_result("read_file",dict(Path=str(workspace/name)),code)
        assert "summary" not in row and "output" not in row
    for invalid in (None,{"args":"hidden"},["hidden"],"",long_text+"\u2067",long_text+"\x00","x\ry"):
        row=tool_result("run_command",command,invalid)
        assert "output" not in row and "truncated" not in row and row["command"]=="go test ./..."
    limit="echo "+"字"*339+"ab"
    assert len(limit.encode())==1024 and t.public_command(json.dumps(limit))==limit
    for line in (None,{"command":"hidden"},["hidden"],"   ","x\ny","x\u202ey",limit+"!"):
        row=tool_result("run_command",dict(CommandLine=line),"do not show")
        assert "output" not in row and "command" not in row
    for changes in (dict(error="private"),dict(truncated_fields=["content"]),dict(status="RUNNING")):
        assert "output" not in tool_result("read_file",read,code,**changes)
    assert "output" not in tool_result("read_file",dict(Path=str(workspace/".env")),code)
    assert "output" not in tool_result("write_file",read,"hidden")
    rows=t.bounded([dict(type="tool",tool="read",summary="sample.py",output="x "*2048) for _ in range(20)])
    assert 0 < sum(t.detail_size(s) for s in rows)<=t.MAX_DETAIL
    assert "output" not in rows[0] and rows[-1]["output"]
    print("PASS projected command and read excerpts, file exclusions, UTF-8 and aggregate limits")
