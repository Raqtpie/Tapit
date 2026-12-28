"""Real-time synthetic AGY native waiting-step persistence and Link restart."""
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import time
import traceback


def utc(value=None):
    return datetime.fromtimestamp(time.time() if value is None else value,timezone.utc).isoformat(timespec="milliseconds")


def write(name, value):
    temp = folder/(name+".tmp")
    temp.write_text(json.dumps(value, ensure_ascii=False, indent=2)+"\n")
    temp.replace(folder/name)


def checkpoint(event):
    status.update(event=event, updated_at=utc())
    write("status.json", status)
    with (folder/"checkpoints.jsonl").open("a") as f:
        f.write(json.dumps(status,ensure_ascii=False)+"\n")
        f.flush()
        os.fsync(f.fileno())


def start_link(lab):
    worker=subprocess.Popen([sys.executable,"-IB","worker.py"],cwd=lab.library,
                            env=lab.env,stdin=subprocess.DEVNULL)
    processes.append(worker)
    deadline=time.monotonic()+12
    while worker.poll() is None and time.monotonic()<deadline:
        try:
            if lab.sidecar("capabilities")["native_command"]:
                return worker
        except (FileNotFoundError,ConnectionRefusedError):
            pass
        time.sleep(.05)
    raise RuntimeError("synthetic Link did not start")


def run(recover=False):
    # The old soak waited on a Tapit-created phone ticket. Current Link
    # has no such gate. Hold a synthetic native waiting step instead.
    from contextlib import ExitStack
    from http.server import HTTPServer
    import threading
    sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"scopes"))
    from scope import Host, Lab, ONCE, REF, pending, uid
    def read(lab):
        return lab.sidecar("read",**lab.read_options,include_native_command=True).get("approval")
    def deny(lab,card):
        return lab.sidecar("decide",**{k:card[k]for k in REF},choice="deny")
    def terminate(proc):
        if proc.poll() is None:
            proc.terminate()
            proc.wait(6)
    write("source-sha256.json",{p.name:hashlib.sha256(p.read_bytes()).hexdigest() for p in source.glob("*.py")})
    state.mkdir()
    status["reference_kind"]="host_step"
    with ExitStack() as stack:
        cases={}
        for seconds in ((5,10) if recover else (1800,7200)):
            server=stack.enter_context(HTTPServer(("127.0.0.1",0),Host))
            server.lab=lab=Lab(state/str(seconds),server.server_port)
            loop=threading.Thread(target=server.serve_forever,daemon=True)
            loop.start()
            stack.callback(server.shutdown)
            proc=start_link(lab)
            stack.callback(terminate,proc)
            call=uid()
            args=dict(CommandLine="echo isolated",WaitMsBeforeAsync=1000)
            assert lab.hook("run_command",args,call)=={}
            assert read(lab) is None
            lab.show(pending("run_command",call,args,"command",args["CommandLine"],scopes=(ONCE,)))
            card=read(lab)
            assert card and card["host_managed"] and card["expires_at_ms"]==0
            cases[seconds]=[lab,proc,call,card]
        start,mono=time.time(),time.monotonic()
        status["started_at"]=utc(start)
        for seconds,(lab,proc,call,card) in cases.items():
            key=json.dumps([lab.sid,lab.trajectory,lab.count-1,call]).encode()
            status["cases"][seconds]=dict(state="waiting",due=utc(start+seconds),reads=1,
                fingerprint=hashlib.sha256(key).hexdigest()[:16])
        checkpoint("armed")
        if recover:
            for seconds,(lab,proc,call,card) in cases.items():
                terminate(proc)
                # No live hook is needed for recovery, only a pending host
                # interaction and its matching private, empty observation.
                fresh=start_link(lab)
                stack.callback(terminate,fresh)
                renewed=read(lab)
                assert renewed and renewed!=card and renewed["details"]==card["details"]
                assert deny(lab,card)=={"unavailable":True} and not lab.receipts
                assert read(lab)==renewed
                cases[seconds]=[lab,fresh,call,renewed]
                status.setdefault("restarts",[]).append(dict(previous=proc.pid,replacement=fresh.pid,at=utc()))
            checkpoint("restarted")
        while True:
            if (folder/"stop").exists():
                raise RuntimeError("Stopped by operator")
            wall,elapsed=time.time()-start,time.monotonic()-mono
            remaining=[]
            for seconds,(lab,proc,call,card) in cases.items():
                case=status["cases"][seconds]
                if case["state"]=="passed":
                    continue
                assert proc.poll() is None and read(lab)==card
                case["reads"]+=1
                wait=seconds-min(wall,elapsed)
                if wait>0:
                    remaining.append(wait)
                    continue
                assert deny(lab,card)=={} and deny(lab,card)=={"unavailable":True}
                assert read(lab) is None and lab.receipts==[dict(allow=False,scope=ONCE)]
                assert not (lab.base/"unexpected-command").exists()
                case.update(state="passed",decision="deny",duplicate="unavailable",ended_at=utc(),
                            wall_seconds=round(wall,3),monotonic_seconds=round(elapsed,3))
                write(f"result-{seconds}.json",case)
                checkpoint(f"passed-{seconds}")
            if not remaining:
                break
            checkpoint("waiting")
            time.sleep(min(60,min(remaining)))
        checkpoint("passed")


if __name__=="__main__":
    if not __debug__ or not sys.flags.isolated:
        raise SystemExit("Run with Python -IB")
    os.umask(0o077)
    source=Path(__file__).resolve().parents[2]/"plugin"
    folder=Path(sys.argv[1]).resolve(strict=True)
    version=sys.argv[2]
    assert sys.argv[3:] in ([],["--restart-test"])
    recovery=bool(sys.argv[3:])
    assert folder.stat().st_uid==os.getuid() and not folder.stat().st_mode&0o077
    state=folder/"state"
    assert not state.exists()
    status=dict(supervisor_pid=os.getpid(),version=version,cases={},host="synthetic",transport="Unix socket",
                mode="restart" if recovery else "long")
    processes=[]
    try:
        run(recovery)
    except BaseException:
        traceback.print_exc()
        checkpoint("failed")
        raise
    finally:
        for process in reversed(processes):
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
        write("final.json",status)
