"""Optional macOS integration test. Real Hook/Sidecar, adapter, daemon
and wire codec. The AGY index, permission proposals and host are synthetic.
No tool runs, no actual device, daemon listener or logged-in service required.
"""
from http.server import HTTPServer
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import time

REPO = Path(__file__).resolve().parents[5]
FIXTURE = Path(__file__).resolve().parent
sys.path.insert(0, str(FIXTURE))
from scope import Host, Lab, ONCE, SESSION, child, pending, uid


def build(root):
    overlay = {"Replace": {str(REPO/"internal/daemon/agy040_scope_test.go"):str(FIXTURE/"probe.go.txt")}}
    (root/"overlay.json").write_text(json.dumps(overlay))
    binary = root/"probe"
    env = {k:os.environ[k] for k in ("PATH","GOROOT","GOCACHE","GOMODCACHE") if k in os.environ}
    env.update(GOENV="off", GOTOOLCHAIN="local", GOPROXY="off", GOTELEMETRY="off")
    if not env.get("GOMODCACHE"):
        env["GOMODCACHE"] = subprocess.check_output(["go","env","GOMODCACHE"],cwd=REPO,
            env=dict(env, HOME=str(Path.home())),text=True).strip()
    env.update(HOME=str(root),TMPDIR=str(root))
    subprocess.run(["go","test","-c","-mod=readonly","-p=2","-overlay="+str(root/"overlay.json"),
                    "-o",str(binary),"./internal/daemon"],env=env,cwd=REPO,check=True)
    return binary


def exercise(lab):
    # A new local conversation with no phone-originated message in this installation.
    read = lab.base/"read"
    read.mkdir()
    st = read.stat()
    target = read/"note.txt"
    target.write_text("private fixture text")
    cfgfile = lab.state/"scope.json"
    config = json.loads(cfgfile.read_text())
    config.update(session_read_root=str(read),session_read_identity=f"{st.st_dev}:{st.st_ino}",
                  outside_sandbox=True)
    cfgfile.write_text(json.dumps(config))
    lab.read_options["include_approval_scopes"]=True
    assert "approval.scopes" in lab.rpc("caps")
    # A passive observer never creates its own card. Exercise unapproved
    # legacy grants, the absence of a waiting step and a stale forced card.
    plain = dict(CommandLine="echo fixture",WaitMsBeforeAsync=5000)
    cfgfile.write_text(json.dumps(dict(config,native_command=False)))
    call=uid()
    assert lab.hook("run_command",plain,call)=={}
    lab.read(None)
    lab.show(pending("run_command",call,plain,"command",plain["CommandLine"]))
    lab.read(None)
    cfgfile.write_text(json.dumps(config))
    lab.read(None)
    call=uid()
    assert lab.hook("run_command",plain,call)=={}
    lab.read(None)
    lab.show(pending("run_command",call,plain,"command",plain["CommandLine"],
                     forced=dict(decision="force_ask",reason="legacy")))
    lab.read(None)
    call=uid()
    assert lab.hook("run_command",plain,call)=={}
    lab.show(pending("run_command",call,plain,"command",plain["CommandLine"],
                     pattern="echo",scopes=(ONCE,SESSION)))
    card=lab.read("command")
    assert not card["details"].get("outside_sandbox") and not card["details"].get("session_rule")
    lab.decide(card,"deny","submitted")
    assert lab.receipts==[dict(allow=False,scope=ONCE)]
    args=dict(Path=str(target))
    call=uid()
    assert lab.hook("read_file",args,call)=={}
    lab.show(pending("read_file",call,args,"read_file",str(target),pattern=str(read),scopes=(ONCE,SESSION)))
    for option in ("include_approval_scopes","include_approval_details","include_host_lifetime"):
        lab.read(None,**{option:False})
    card=lab.read("read")
    assert card["details"]==dict(operation="read",target_kind="file",negative="decline",target=str(target),
                                  content="",directory_access="read",session_directory=str(read))
    lab.decide(card,"directory_session","submitted")
    lab.decide(card,"directory_session","approval_unavailable")
    assert lab.receipts[-1]==dict(allow=True,scope=SESSION,persistGrants=dict(allow=[f"read_file({read})"]))

    line="/usr/bin/printf Fixture"
    args=dict(CommandLine=line,WaitMsBeforeAsync=5000,BypassSandbox=True)
    call=uid()
    gate=lab.hook("run_command",args,call)
    assert gate=={}
    lab.show(pending("run_command",call,args,"command",line,scopes=(ONCE,)))
    lab.read(None,include_approval_scopes=False)
    card=lab.read("command")
    assert card["details"]["outside_sandbox"]
    lab.decide(card,"once","submitted")
    assert lab.receipts[-1]==dict(allow=True,scope=ONCE)

    config.update(session_approvals=True)
    cfgfile.write_text(json.dumps(config))
    prefix="/usr/bin/printf"
    for scopes in ((),(ONCE,SESSION)):
        call=uid()
        assert lab.hook("run_command",args,call)=={}
        lab.show(pending("run_command",call,args,"command",line,pattern=prefix,scopes=scopes))
        lab.read(None,include_approval_scopes=False)
        reply=lab.rpc("read",Read=lab.read_options)
        assert reply["kind"]=="approval.request"
        card=reply["body"]
        d=card["details"]
        assert d["outside_sandbox"] and d["content"]==line and d["target"]==lab.work.name
        assert "persistent_rule" not in d
        lab.decide(card,"persistent","approval_unavailable")
        if not scopes:
            assert "session_rule" not in d
            lab.decide(card,"session","approval_unavailable")
            lab.decide(card,"deny","submitted")
            assert lab.receipts[-1]==dict(allow=False,scope=ONCE)
        else:
            assert d["allow_session"] and d["session_rule"]==prefix
            lab.decide(card,"session","submitted")
            assert lab.receipts[-1]==dict(allow=True,scope=SESSION,persistGrants=dict(allow=[f"command({prefix})"]))
        lab.decide(card,"once","approval_unavailable")
    # Fixed reads can offer an exact user-level file grant on the original
    # unfiltered card. Saving the shared folder is never a possible result.
    config.update(persistent_read=True)
    cfgfile.write_text(json.dumps(config))
    args=dict(Path=str(target))
    call=uid()
    assert lab.hook("read_file",args,call)=={}
    lab.show(pending("read_file",call,args,"read_file",str(target),description="Read fixture"))
    card=lab.read("read")
    rule=f"read_file({target})"
    assert card["details"]["persistent_rule"]==rule and card["details"]["persistent_scope"]=="user"
    lab.decide(card,"persistent","submitted")
    assert lab.receipts[-1]==dict(allow=True,scope="PERMISSION_SCOPE_GLOBAL",persistGrants=dict(allow=[rule]))

    # Single-file requests and fixed write directories also cross the control wire
    # as structured details with distinct scopes.
    for directory in (lab.text,lab.directory):
        path=directory/"new.txt"
        call=uid()
        args=dict(Path=str(path),Content="fixture")
        gate=lab.hook("write_file",args,call)
        assert gate=={}
        options={} if directory==lab.text else {"pattern":str(directory)}
        lab.show(pending("write_file",call,args,"write_file",str(path),**options))
        card=lab.read("create")
        if directory==lab.text:
            assert card["details"]["target"]=="new.txt" and "session_directory" not in card["details"]
            lab.decide(card,"deny","submitted")
            assert lab.receipts[-1]==dict(allow=False,scope=ONCE)
        else:
            assert card["details"]["target"]==str(path) and card["details"]["session_directory"]==str(directory)
            lab.decide(card,"directory_session","submitted")
            assert lab.receipts[-1]==dict(allow=True,scope=SESSION,persistGrants=dict(allow=[f"write_file({directory})"]))
        assert not path.exists()

    # Only the dynamic grant allows selecting an ancestor. No arbitrary paths
    # leave the client, and the same permission cannot be saved permanently.
    cfgfile.write_text(json.dumps(dict(dynamic_directories=True)))
    caps=lab.rpc("caps")
    assert "approval.read-parents" in caps and "approval.write-parents" in caps
    for operation in ("read","write"):
        folder=lab.base/("dynamic-"+operation)/"inner"
        folder.mkdir(parents=True)
        path=folder/"source.go"
        call=uid()
        action=operation+"_file"
        args=dict(Path=str(path))
        if operation=="read":
            path.write_text("private fixture")
            options={"description":"Read fixture"}
        else:
            args["Content"]="fixture"
            options={"pattern":str(folder)}
        assert lab.hook(action,args,call)=={}
        lab.show(pending(action,call,args,action,str(path),**options))
        card=lab.read("read" if operation=="read" else "create")
        assert card["details"]["target"]==str(path)
        assert "persistent_rule" not in card["details"]
        lab.decide(card,"persistent","approval_unavailable")
        lab.decide(card,"directory_session","submitted",directory_levels=1)
        assert lab.receipts[-1]==dict(allow=True,scope=SESSION,persistGrants=dict(allow=[f"{action}({folder.parent})"]))
        assert path.exists()==(operation=="read")
    assert len(lab.receipts)==10 and not (lab.base/"unexpected-command").exists()
    assert target.read_text()=="private fixture text"
    print("PASS 10 exact AGY receipts through the authenticated control link: once, decline, prefix, saved file and fixed/dynamic directories")


if __name__=="__main__":
    if not sys.flags.isolated or not __debug__:
        raise RuntimeError("Use python3 -IB")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="ag2-",dir="/private/tmp") as tmp, HTTPServer(("127.0.0.1",0),Host) as server:
        root=Path(tmp).resolve()
        binary=build(root)
        server.lab=lab=Lab(root/"lab",server.server_port)
        loop=threading.Thread(target=server.serve_forever,daemon=True)
        loop.start()
        try:
            with child([sys.executable,"-IB","worker.py"], lab.library,lab.env) as worker, \
                    child([str(binary),"-test.run","^TestAGY040ScopeProbe$"],lab.base,lab.env) as lab.go:
                deadline=time.monotonic()+8
                while not (lab.state/"bridge.sock").is_socket():
                    assert worker.poll() is None and time.monotonic()<deadline
                    time.sleep(.025)
                exercise(lab)
                lab.go.stdin.close()
                assert lab.go.wait(8)==0
        finally:
            server.shutdown()
            loop.join(2)
