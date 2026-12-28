"""Manual Android smoke test. Real Tapit processes and plugin, synthetic AGY.

Pass a fresh private directory under /private/tmp with new tools/tapit and
tools/tapit-server binaries. No real AGY process, device access, account or
external model. This script never generates an invitation. After startup, a
tester can run ./control pair in the private directory for a 5-minute PNG.
No file operation or command from the approval cards is actually executed.
"""
from contextlib import ExitStack
from http.server import HTTPServer, BaseHTTPRequestHandler
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import socketserver
import sqlite3
import subprocess
import sys
import threading
import time

REPO = Path(__file__).resolve().parents[5]
sys.path.insert(0, str(Path(__file__).resolve().parent))
from scope import Lab, ONCE, SESSION, PLUGIN, VERSION, child, field, pending, uid

RELAY = "127.0.0.1:57952"
DAEMON = "127.0.0.1:57953"
TITLE = "审批范围联调"
PROJECT = "AGY 合成测试"
PARENTS = os.getenv("TAPIT_TEST_AGY_PARENTS") == "1"
CASES = ("read", "write") if PARENTS else ("read", "outside", "prefix")
PREFIX = "/usr/bin/printf"


def write_json(path, value):
    staged = path.with_suffix(".new")
    staged.write_text(json.dumps(value, ensure_ascii=False, indent=2)+"\n")
    staged.replace(path)


class PhoneLab(Lab):
    def __init__(self, folder, port):
        super().__init__(folder/"lab", port)
        self.folder = folder
        self.lock = threading.RLock()
        self.which = None
        self.started = None
        self.pending_step = None
        self.finished = []
        self.error = ""
        self.project = uid()
        self.read_dir = self.base/"reading"
        self.read_dir.mkdir()
        if PARENTS:
            self.read_dir = self.read_dir/"inbox"
            self.read_dir.mkdir()
        self.target = self.read_dir/("note.go" if PARENTS else "note.txt")
        self.target.write_text("synthetic fixture only")
        self.log = self.source/"brain"/self.sid/"transcript.jsonl"
        self.log.parent.mkdir(parents=True)
        # Restrict the rendered worker to a single fake project. No actual
        # plugin installation, no launch agent and no message submission.
        (self.state/"enabled").write_text("projects")
        source = (PLUGIN/"worker.py").read_text().replace("@@VERSION@@", VERSION)
        for k, v in dict(ROOT=str(self.state), SESSION="projects", WRITE_ROOT="", NATIVE_STOP=False).items():
            source = source.replace("@@"+k+"@@", repr(v))
        (self.library/"worker.py").write_text(source)
        self.set_scope(False)
        with sqlite3.connect(self.index) as db:
            db.execute("UPDATE conversation_summaries SET project_id=?, title=?", (self.project, TITLE))
        text = "模拟宿主已就绪。这里只核对审批回执，不会执行命令或读取文件内容。"
        self.transcript(0, "USER_INPUT", "<USER_REQUEST>请核对三种审批的授权范围。</USER_REQUEST>")
        self.transcript(1, "PLANNER_RESPONSE", text)
        with sqlite3.connect(self.steps) as db:
            db.execute("UPDATE steps SET step_payload=? WHERE idx=0", (field(19,field(12,field(1,field(1,1001)))),))
            db.execute("UPDATE steps SET step_payload=? WHERE idx=1", (field(20,field(1,text)),))
        self.summary(False)
        self.read_options.update(include_approval_scopes=True,include_native_command=True)

    def set_scope(self, allow_session):
        cfg = dict(projects=[dict(id=self.project,name=PROJECT,can_create=False)],
                   native_command=True, outside_sandbox=True, session_approvals=allow_session)
        if PARENTS:
            write_json(self.state/"scope.json",dict(projects=cfg["projects"], dynamic_directories=True))
            return
        for key,d in (("command",self.work),("session_read",self.read_dir)):
            st=d.stat()
            cfg[key+"_root"]=str(d)
            cfg[key+"_identity"]=f"{st.st_dev}:{st.st_ino}"
        write_json(self.state/"scope.json",cfg)

    def summary(self, running):
        raw=field(4,self.trajectory)+field(15,field(19,1))
        status="CASCADE_RUN_STATUS_RUNNING" if running else "CASCADE_RUN_STATUS_IDLE"
        with sqlite3.connect(self.index) as db:
            db.execute("UPDATE conversation_summaries SET raw_summary=?,status=?,not_fully_idle=?,step_count=?,last_modified_time=?",
                       (raw,status,int(running),self.count,int(time.time())))

    def transcript(self, idx, kind, text):
        entry=dict(type=kind,step_index=idx,created_at=time.time(),content=text)
        with self.log.open("a") as f:
            f.write(json.dumps(entry,ensure_ascii=False)+"\n")

    def available(self):
        return next((case for case in CASES if case not in self.finished),None)

    def state_report(self):
        with self.lock:
            return dict(host="synthetic AGY", plugin=VERSION, project=PROJECT, session=TITLE,
                        pending=self.which, next=None if self.which else self.available(),
                        passed=self.finished, receipts=self.receipts, error=self.error,
                        unexpected_agentapi=(self.base/"unexpected-command").exists())

    def request(self, case):
        with self.lock:
            if self.which or not self.available() or self.error:
                raise RuntimeError("fixture not ready for another step")
            name=self.available()
            if case and case!=name:
                raise RuntimeError("wrong step order")
            self.set_scope(name=="prefix")
            self.summary(True)
            call=uid()
            if name=="read":
                args=dict(Path=str(self.target))
                assert self.hook("read_file",args,call)=={}
                item=pending("read_file",call,args,"read_file",args["Path"],
                             pattern=str(self.read_dir),scopes=(ONCE,SESSION))
            elif name=="write":
                args=dict(Path=str(self.read_dir/"new.go"),Content="package fixture",Overwrite=False)
                assert self.hook("write_file",args,call)=={}
                item=pending("write_file",call,args,"write_file",args["Path"],pattern=str(self.read_dir))
            else:
                line=PREFIX+(" OUTSIDE_ONCE" if name=="outside" else " SESSION_PREFIX")
                args=dict(CommandLine=line,WaitMsBeforeAsync=5000,BypassSandbox=True)
                gate=self.hook("run_command",args,call)
                if name=="outside":
                    assert gate=={}
                    item=pending("run_command",call,args,"command",line,scopes=(ONCE,))
                else:
                    assert gate=={}
                    item=pending("run_command",call,args,"command",line,pattern=PREFIX,scopes=(ONCE,SESSION))
            self.which=name
            self.pending_step=self.count
            self.started=time.time()
            self.show(item)
        # Verify what the unmodified sidecar offers. No decision is sent.
        card=self.sidecar("read",**self.read_options)["approval"]
        d=card["details"]
        assert card["host_managed"] and card["expires_at_ms"]==0 and "persistent_rule" not in d
        if name=="read":
            assert d==dict(operation="read",target_kind="file",target=str(self.target),content="",
                           session_directory=str(self.read_dir),directory_access="read",negative="decline")
        elif name=="write":
            assert d==dict(operation="create",target_kind="file",target=args["Path"],content=args["Content"],
                           session_directory=str(self.read_dir),directory_access="write",negative="decline")
        else:
            assert d["outside_sandbox"] and d["content"]==line
            assert d.get("allow_session",False)==(name=="prefix")
            assert d.get("session_rule")== (PREFIX if name=="prefix" else None)

    def complete(self, data):
        name=self.which
        if not name:
            raise ValueError("no live proposal")
        value=data["interaction"]["permission"]
        assert data==dict(cascadeId=self.sid,interaction=dict(trajectoryId=self.trajectory,
                    stepIndex=self.pending_step,permission=value))
        expected=dict(allow=True,scope=ONCE)
        if name in ("read","write","prefix"):
            directory = self.read_dir.parent if PARENTS else self.read_dir
            rule=f"{name}_file({directory})" if name!="prefix" else f"command({PREFIX})"
            expected=dict(allow=True,scope=SESSION,persistGrants=dict(allow=[rule]))
        if value not in (expected,dict(allow=False,scope=ONCE),dict(allow=True,scope=ONCE)):
            self.error="unexpected permission response"
            raise ValueError(self.error)
        matched=value==expected
        if matched:
            self.finished.append(name)
        safe=json.loads(json.dumps(value).replace(str(self.base/"reading"),"<fixture>/reading"))
        self.receipts.append(dict(case=name,step=self.pending_step,matched=matched,permission=safe,
                                  started_at_ms=int(self.started*1000),answered_at_ms=int(time.time()*1000)))
        label={"read":"本对话目录只读","write":"本对话目录读写","outside":"沙箱外仅本次","prefix":"本对话命令前缀"}[name]
        text=f"模拟宿主已核对「{label}」回执。" if matched else "模拟宿主已收到其他决定，本次请求已结束。"
        with sqlite3.connect(self.steps) as db:
            db.execute("UPDATE steps SET status=3 WHERE idx=?",(self.pending_step,))
            db.execute("INSERT INTO steps VALUES(?,15,3,?)",(self.count,field(20,field(1,text))))
        self.transcript(self.count,"PLANNER_RESPONSE",text)
        self.count+=1
        self.which=None
        self.pending_step=None
        self.summary(False)
        write_json(self.folder/"receipts.json",self.state_report())
        return {}

    def native(self, name, data):
        with self.lock:
            if name=="GetConversationMetadata" and data==dict(conversationId=self.sid):
                return dict(trajectoryId=self.trajectory,numSteps=self.count,
                            metadata=dict(rootConversationId=self.sid,projectId=self.project))
            if name=="GetCascadeTrajectorySteps" and self.which and data==dict(
                    cascadeId=self.sid,stepOffset=self.pending_step,disableRehydration=True):
                return dict(steps=[self.latest])
            if name=="HandleCascadeUserInteraction":
                return self.complete(data)
            if name=="GetCascadeModelConfigData" and data=={}:
                return dict(clientModelConfigs=[dict(modelId="fixture",label="合成模型",
                                  modelOrAlias=dict(model="MODEL_PLACEHOLDER_M1"))])
            if name=="ReadProjects" and data==dict(ids=[self.project]):
                return dict(projects=[dict(id=self.project,name=PROJECT)])
            if name=="GetPermissionSettings" and data=={}:
                return dict(globalPreset="AGENT_PERMISSION_PRESET_DEFAULT")
            raise ValueError("unsupported fixture operation")

    def check(self):
        sessions=self.sidecar("list",agent="agy",include_activity=True)["snapshot"]
        assert sessions["projects"]==[dict(id=self.project,name=PROJECT,can_create=False)]
        assert len(sessions["sessions"])==1 and sessions["sessions"][0]["title"]==TITLE
        assert sessions["sessions"][0]["activity"]=="idle"
        page=self.sidecar("history",session_id=self.sid)["page"]
        assert [x["role"] for x in page["entries"]]==["user","assistant"]
        delta=self.sidecar("read",**self.read_options)["delta"]
        assert delta["state"]=="completed" and delta["text"]==page["entries"][-1]["text"]
        assert self.sidecar("model.read",session_id=self.sid)["selection"]["model"]=="fixture"
        assert self.sidecar("permission.read",session_id=self.sid,include_origin=True)["preset"]["mode"]=="review"


class FakeAGY(BaseHTTPRequestHandler):
    def log_message(self,*args):
        pass

    def do_POST(self):
        prefix="/exa.language_server_pb.LanguageServerService/"
        if not self.path.startswith(prefix) or self.headers.get("x-codeium-csrf-token")!="synthetic":
            self.send_error(403)
            return
        try:
            size=int(self.headers["Content-Length"])
            assert 0 < size < 1<<17
            value=self.server.lab.native(self.path[len(prefix):],json.loads(self.rfile.read(size)))
        except (KeyError, AssertionError, ValueError):
            self.send_error(400)
            return
        self.send_response(200)
        self.send_header("Content-Type","application/json")
        self.end_headers()
        self.wfile.write(json.dumps(value).encode())


class Control(socketserver.StreamRequestHandler):
    def handle(self):
        self.connection.settimeout(4)
        op=self.rfile.readline(100).decode().strip().split()
        try:
            if op==["next"] or len(op)==2 and op[0]=="next" and op[1] in CASES:
                self.server.lab.request(op[1] if len(op)==2 else None)
            elif op==["stop"]:
                self.server.stop.set()
            elif op!=["status"]:
                raise ValueError()
            response=self.server.lab.state_report()
        except Exception as err:
            response={"error":type(err).__name__,"state":self.server.lab.state_report()}
        self.wfile.write(json.dumps(response,ensure_ascii=False).encode()+b"\n")


def ready(process, stream):
    import select
    assert select.select([stream],[],[],12)[0]
    line=stream.readline()
    assert process.poll() is None and line, "process failed to start"
    return line


def stop(p):
    if p.poll() is None:
        p.terminate()
        p.wait(8)


def run(folder):
    assert folder.parent==Path("/private/tmp") and folder.name.startswith("ag2phone-")
    assert folder.stat().st_uid==os.getuid() and folder.stat().st_mode&0o077==0
    assert not (folder/"lab").exists()
    command = folder/"control"
    assert not os.path.lexists(command)
    shutil.copyfile(Path(__file__).with_name("control.sh"),command)
    command.chmod(0o700)
    stop_event=threading.Event()
    for s in (signal.SIGTERM,signal.SIGINT):
        signal.signal(s, lambda *_:stop_event.set())
    with ExitStack() as stack:
        agy=stack.enter_context(HTTPServer(("127.0.0.1",0),FakeAGY))
        agy.lab=lab=PhoneLab(folder,agy.server_port)
        loop=threading.Thread(target=agy.serve_forever,daemon=True)
        loop.start()
        stack.callback(agy.shutdown)
        env=dict(HOME=str(lab.base),TMPDIR=str(lab.base),PATH="/usr/bin:/bin")
        cli=[str(folder/"tools/tapit"),"--home",str(lab.state.parent),"--json"]
        def call(*args):
            return json.loads(subprocess.check_output(cli+list(args),env=env,cwd=lab.base,timeout=10))
        call("init","--relay",RELAY)
        config=lab.state.parent/"config.yaml"
        current=config.read_text()
        assert current.count("127.0.0.1:7789")==1
        config.write_text(current.replace("127.0.0.1:7789",DAEMON))
        worker=stack.enter_context(child([sys.executable,"-IB","worker.py"],lab.library,lab.env))
        deadline=time.monotonic()+10
        while not (lab.state/"bridge.sock").is_socket():
            assert worker.poll() is None and time.monotonic()<deadline
            time.sleep(.025)
        lab.check()
        relay=subprocess.Popen([str(folder/"tools/tapit-server"),"--listen",RELAY],cwd=lab.base,
                               env=env,stdin=subprocess.DEVNULL,stdout=subprocess.DEVNULL,stderr=subprocess.PIPE,text=True)
        stack.callback(stop,relay)
        assert "listening on "+RELAY in ready(relay,relay.stderr)
        daemon=subprocess.Popen(cli+["daemon","--relay",RELAY],cwd=lab.base,env=env,
                                stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,text=True)
        stack.callback(stop,daemon)
        assert json.loads(ready(daemon,daemon.stdout))==dict(service="tapit-daemon",listen=DAEMON)
        assert call("status")["daemon_reachable"] and not call("devices")
        path=folder/"fixture.sock"
        server=stack.enter_context(socketserver.UnixStreamServer(str(path),Control))
        stack.callback(path.unlink,missing_ok=True)
        server.timeout=.5
        server.lab,server.stop=lab,stop_event
        print("READY", folder, RELAY, DAEMON, VERSION, flush=True)
        while not stop_event.is_set():
            assert all(p.poll() is None for p in (worker,relay,daemon))
            server.handle_request()
        print("STOPPING",lab.finished,flush=True)


if __name__=="__main__":
    if not __debug__ or not sys.flags.isolated:
        raise RuntimeError("Use python3 -IB")
    os.umask(0o077)
    run(Path(sys.argv[1]).resolve())
