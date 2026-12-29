"""Observe tool events without changing the host's own permission decision."""
import hashlib
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent/"sidecars"/"link"))
from telemetry import notify
from native_command import observe_command
from native_directory import observe, observe_read
from worker import (SOCKET, current, private, authorized, native_command_scope, directory_scope,
                    read_scope, dynamic_directory, submissions)


def capture(data, sid, tool, args):
    # Only an empty binding is recorded. No request is sent to the phone
    # unless a matching native waiting step is later independently observed.
    if data.get("rootConversationId") != sid or not isinstance(args, dict):
        return
    name = tool.get("name")
    if name == "run_command":
        scope = native_command_scope()
        if (not scope or data.get("workspacePaths") != [str(scope.root)]
                or data.get("cwd") != str(scope.root)):
            return
        outside = args.get("BypassSandbox") is True
        if outside and (not scope.outside or submissions.read(sid)
                        or not isinstance(data.get("lastUserInput"), str) or not data["lastUserInput"].strip()):
            return
        turn, state, *_ = current(sid)
        if state == "running":
            observe_command(scope,sid,turn,data.get("stepIdx"),tool.get("id"),args,outside)
        return
    if name not in ("read_file", "write_file"):
        return
    path = args.get("Path")
    if not isinstance(path, str):
        return
    read = name == "read_file"
    dynamic = dynamic_directory(path, read)
    scope = (read_scope() if read else directory_scope()) or dynamic
    if not scope or Path(path).parent != scope.root:
        return
    turn, state, step, _ = current(sid)
    if state != "running":
        return
    # A fixed directory grant was limited to desktop-originated activity.
    # Missing provenance can only suppress phone forwarding, never the tool.
    binding = submissions.read(sid)
    if binding and submissions.active(sid, binding, turn, state, step):
        prompt = data.get("lastUserInput")
        if not isinstance(prompt,str) or not prompt.strip():
            return
        if not dynamic and (binding.get("steering") or binding.get("structured")
                            or hashlib.sha256(prompt.strip().encode()).hexdigest() == binding["hash"]):
            return
    remember = observe_read if read else observe
    remember(scope, sid, turn, data.get("stepIdx"), tool.get("id"), args)


def handle():
    try:
        data = json.load(sys.stdin)
        event, sid = data.get("hookEventName"), data.get("conversationId")
        if event == "PostToolUse":
            # Only a known pre-event may be completed. Never replace output.
            notify(SOCKET, data)
        elif event == "PreToolUse" and private() and authorized(sid):
            notify(SOCKET, data)
            tool = data.get("toolCall") or {}
            capture(data, sid, tool, tool.get("args"))
    except Exception:
        # Missing scope, unavailable IPC and malformed observations all have
        # the same effect: the desktop continues its normal policy evaluation.
        pass
    return {}


def guide():
    from link_platform import connect_local
    data = json.load(sys.stdin)
    sid = data.get("conversationId")
    if (not private() or not sid or data.get("rootConversationId") != sid
            or data.get("hookEventName") not in ("PreInvocation","PostInvocation")):
        return
    body = dict(session_id=sid, phase=data["hookEventName"],
                initial=data.get("initialNumSteps",0), invocation=data.get("invocationNum",0))
    with connect_local(SOCKET,1) as peer:
        peer.sendall(json.dumps(dict(op="hook.steer",body=body)).encode()+b"\n")
        with peer.makefile("rb") as stream:
            reply = json.loads(stream.readline(131072))
        if reply.get("ok") is True:
            print(json.dumps(reply["data"]),flush=True)
            try:
                peer.sendall(b"written\n")
            except OSError:
                pass
            return True


if sys.argv[1:] == ["--steer"]:
    try:
        delivered = guide()
    except Exception:
        delivered = False
    if not delivered:
        print("{}")
    raise SystemExit(0)


try:
    print(json.dumps(handle()))
except Exception:
    print("{}")
