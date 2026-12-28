"""A synthetic SDK pre-event alone is never a desktop approval."""
import io
import json
from pathlib import Path
import socket
import sys
import threading
from types import ModuleType
from unittest.mock import patch
import uuid


def observe_via_bridge(root, call):
    # SDK and Desktop session identifiers are not interchangeable. Only the
    # command, arguments and native tool ID come from the SDK. The explicitly
    # synthetic root, turn and workspace belong to this test alone.
    assert call.id and call.step_id and call.name == "run_command"
    assert call.args["CommandLine"] == "tapit_nonexistent_fixture"
    plugin = Path(__file__).resolve().parents[2]/"plugin"
    state, work = root/"tapit", root/"work"
    state.mkdir(mode=0o700)
    sid = str(uuid.uuid4())
    (state/"owner").write_text(str(uuid.uuid4()))
    (state/"enabled").write_text(sid)
    st = work.stat()
    (state/"scope.json").write_text(json.dumps(dict(command_root=str(work),
                                                    command_identity=f"{st.st_dev}:{st.st_ino}")))
    for f in state.iterdir():
        f.chmod(0o600)
    code = (plugin/"worker.py").read_text()
    for key, value in dict(ROOT=str(state), SESSION=sid, WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@"+key+"@@", repr(value))
    worker = ModuleType("worker")
    worker.__file__ = str(plugin/"worker.py")
    with patch.dict(sys.modules,worker=worker), patch.object(sys,"path",sys.path[:]):
        exec(compile(code,"synthetic_worker","exec"),worker.__dict__)
        worker.current = lambda _: ("3","running",4,"")
        worker.native = lambda *a: (_ for _ in ()).throw(AssertionError("unexpected desktop access"))
        hook = {"__file__":str(state/"hook.py")}
        source = (plugin/"hook.py").read_text().split("try:\n    print(json.dumps(handle()))")[0]
        exec(compile(source,"synthetic_hook","exec"),hook)
        data = dict(rootConversationId=sid,conversationId=sid,hookEventName="PreToolUse",
                    cwd=str(work),workspacePaths=[str(work)],stepIdx=5)
        tool = dict(id=call.id, name=str(call.name), args=call.args)

        def rpc(op, **body):
            with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
                sock.settimeout(2)
                sock.connect(str(worker.SOCKET))
                sock.sendall(json.dumps(dict(op=op,body=body)).encode()+b"\n")
                with sock.makefile("rb") as reader:
                    result = json.loads(reader.readline())
                assert result["ok"]
                return result["data"]

        with worker.UnixServer(worker.SOCKET,worker.Bridge) as server:
            runner = threading.Thread(target=server.serve_forever,kwargs={"poll_interval":.01},daemon=True)
            runner.start()
            try:
                with patch.object(sys,"stdin",io.StringIO(json.dumps(dict(data,toolCall=tool)))):
                    assert hook["handle"]()=={}
                assert "approval" not in rpc("read",session_id=sid,include_host_lifetime=True)
                assert rpc("decide",session_id=sid,turn_id="3",choice="once")=={"unavailable":True}
            finally:
                server.shutdown()
                runner.join(2)
