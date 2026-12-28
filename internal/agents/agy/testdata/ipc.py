"""Saturate a disposable Link. Observation cannot request or decide anything."""
import json
from pathlib import Path
import socket
import socketserver
import sys
import tempfile
import threading
import time

sys.path.insert(0, str(Path(__file__).resolve().parents[1]/"plugin"))
from bridge_ipc import OVERLOAD, UnixServer
from telemetry import notify


with tempfile.TemporaryDirectory() as folder:
    path=Path(folder).resolve()/"private.sock"
    entered,release=threading.Event(),threading.Event()
    class Busy(socketserver.StreamRequestHandler):
        def handle(self):
            entered.set()
            release.wait(3)
    event=dict(conversationId="isolated",rootConversationId="isolated",stepIdx=1,hookEventName="PreToolUse",
               toolCall=dict(name="run_command",id="test",args=dict(CommandLine="unexecuted")))
    with UnixServer(path,Busy,workers=1) as server, socket.socket(socket.AF_UNIX) as parked:
        runner=threading.Thread(target=server.serve_forever,kwargs=dict(poll_interval=.01),daemon=True)
        runner.start()
        try:
            parked.connect(str(path))
            assert entered.wait(2)
            with socket.socket(socket.AF_UNIX) as peer:
                peer.settimeout(1)
                peer.connect(str(path))
                assert json.loads(peer.makefile("rb").readline())==OVERLOAD
            start=time.monotonic()
            assert notify(path,event) is None
            assert time.monotonic()-start < 1 and not release.is_set()
        finally:
            release.set()
            server.shutdown()
            runner.join(2)
    assert notify(path,event) is None
print("PASS bounded observer under full Unix server and missing Link")
