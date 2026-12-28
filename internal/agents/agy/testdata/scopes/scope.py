"""Exercise the shipped Tapit AGY hook, bridge, Go adapter and daemon.

Only an isolated synthetic AGY index, dummy agentapi and loopback host are used.
The host records acknowledgements. It cannot execute or approve real tools.
"""

from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import json
import os
import re
import select
import shutil
import socket
import sqlite3
import subprocess
import sys
import uuid

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[4]
PLUGIN = REPO / "internal/agents/agy/plugin"
VERSION = re.search(r'\bAGY\s+= "([^"]+)"', (REPO / "internal/release/release.go").read_text())[1]
ONCE, SESSION = "PERMISSION_SCOPE_ONCE", "PERMISSION_SCOPE_CONVERSATION"
REF = ("session_id", "turn_id", "call_id", "instance_id", "approval_id")


def uid():
    return str(uuid.uuid4())


def varint(value):
    return bytes([value]) if value < 128 else bytes([128 | value & 127]) + varint(value >> 7)


def field(n, v):
    if type(v) is int:
        return varint(n << 3) + varint(v)
    if isinstance(v, str):
        v = v.encode()
    return varint(n << 3 | 2) + varint(len(v)) + v


class Host(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        lab = self.server.lab
        assert self.client_address[0] == "127.0.0.1"
        assert self.headers["x-codeium-csrf-token"] == "synthetic"
        prefix = "/exa.language_server_pb.LanguageServerService/"
        assert self.path.startswith(prefix)
        name = self.path[len(prefix) :]
        data = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if name == "GetConversationMetadata":
            assert data == {"conversationId": lab.sid}
            result = dict(
                trajectoryId=lab.trajectory,
                numSteps=lab.count,
                metadata=dict(rootConversationId=lab.sid),
            )
        elif name == "GetCascadeTrajectorySteps":
            assert data == dict(cascadeId=lab.sid, stepOffset=lab.count - 1, disableRehydration=True)
            result = dict(steps=[lab.latest])
        elif name == "HandleCascadeUserInteraction":
            it = data["interaction"]
            assert data == dict(
                cascadeId=lab.sid,
                interaction=dict(
                    trajectoryId=lab.trajectory, stepIndex=lab.count - 1, permission=it["permission"]
                ),
            )
            lab.receipts.append(it["permission"])
            result = {}
        else:
            raise AssertionError(name)
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(result).encode())


@contextmanager
def child(args, cwd, env):
    p = subprocess.Popen(
        args, cwd=cwd, env=env, text=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE, bufsize=1
    )
    try:
        yield p
    finally:
        if p.poll() is None:
            p.terminate()
            p.wait(5)


class Lab:
    def __init__(self, base, port):
        self.base, self.sid, self.trajectory = base, uid(), uid()
        self.state = base / "tapit/agy"
        self.plugin = base / "plugin"
        self.library = self.plugin / "sidecars/link"
        self.source = base / ".gemini/antigravity"
        self.work, self.text, self.src, self.directory = (
            base / n for n in ("work", "text", "src", "fixtures")
        )
        self.receipts = []
        for d in (
            self.state,
            self.library,
            self.source / "conversations",
            self.work,
            self.text,
            self.src,
            self.directory,
            base / "bin",
        ):
            d.mkdir(mode=0o700, parents=True)
        (base / "fixture-id").write_text(self.sid)
        # The test double prevents an accidental agentapi invocation.
        (base / "bin/agentapi").write_text('#!/bin/sh\ntouch "$HOME/unexpected-command"\nexit 1\n')
        (base / "bin/agentapi").chmod(0o700)
        self.env = dict(
            HOME=str(base),
            TMPDIR=str(base),
            SCOPE_FIXTURE=self.sid,
            PATH=f"{base}/bin:/usr/bin:/bin",
            ANTIGRAVITY_CSRF_TOKEN="synthetic",
            ANTIGRAVITY_LS_ADDRESS=f"http://127.0.0.1:{port}",
        )
        self.index = self.source / "conversation_summaries.db"
        self.steps = self.source / "conversations" / (self.sid + ".db")
        with sqlite3.connect(self.index) as db:
            db.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,
                nesting_depth,killed,step_count,status,last_modified_time,not_fully_idle,raw_summary)""")
            db.execute(
                "INSERT INTO conversation_summaries VALUES(?,?,'scope','',0,0,2,'CASCADE_RUN_STATUS_RUNNING',1,1,NULL)",
                (self.sid, uid()),
            )
        with sqlite3.connect(self.steps) as db:
            db.execute("CREATE TABLE steps(idx,step_type,status,step_payload)")
            db.execute("INSERT INTO steps VALUES(0,14,3,NULL),(1,15,3,NULL)")
        self.count = 2
        (self.state / "owner").write_text(uid())
        (self.state / "enabled").write_text(self.sid)
        scope = dict(native_command=True)
        for k, d in (("command", self.work), ("edit", self.src), ("session_write", self.directory)):
            st = d.stat()
            scope[k + "_root"] = str(d)
            scope[k + "_identity"] = f"{st.st_dev}:{st.st_ino}"
        (self.state / "scope.json").write_text(json.dumps(scope))
        for f in PLUGIN.glob("*.py"):
            if f.name == "worker.py":
                code = f.read_text().replace("@@VERSION@@", VERSION)
                for k, v in dict(
                    ROOT=str(self.state), SESSION=self.sid, WRITE_ROOT=str(self.text), NATIVE_STOP=False
                ).items():
                    code = code.replace("@@" + k + "@@", repr(v))
                (self.library / f.name).write_text(code)
            else:
                shutil.copyfile(f, (self.plugin if f.name == "hook.py" else self.library) / f.name)
        self.read_options = dict(
            session_id=self.sid,
            step=-1,
            include_host_lifetime=True,
            include_approval_details=True,
            include_changes=True,
            include_session_choice=True,
            include_command_file=True,
            include_network=True,
        )

    def hook(self, name, args, call, remote=False, index=None):
        event = dict(
            hookEventName="PreToolUse",
            conversationId=self.sid,
            rootConversationId=self.sid,
            stepIdx=self.count if index is None else index,
            workspacePaths=[str(self.work)],
            cwd=str(self.work),
            lastUserInput="remote" if remote else "desktop",
            toolCall=dict(name=name, args=args, id=call),
        )
        reply = subprocess.run(
            [sys.executable, "-IB", "hook.py"],
            input=json.dumps(event),
            cwd=self.plugin,
            env=self.env,
            timeout=10,
            check=True,
            capture_output=True,
            text=True,
        )
        return json.loads(reply.stdout)

    def sidecar(self, op, **body):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
            s.settimeout(5)
            s.connect(str(self.state / "bridge.sock"))
            s.sendall(json.dumps(dict(op=op, body=body)).encode() + b"\n")
            with s.makefile("rb") as stream:
                reply = json.loads(stream.readline())
        assert reply["ok"], reply
        return reply["data"]

    def rpc(self, op, **opts):
        self.go.stdin.write(json.dumps(dict(Op=op, **opts)) + "\n")
        self.go.stdin.flush()
        assert select.select([self.go.stdout], [], [], 10)[0], "daemon fixture timeout"
        value = self.go.stdout.readline()
        assert value.startswith(("{", "[")), value
        return json.loads(value)

    def read(self, operation=None, **flags):
        reply = self.rpc("read", Read=dict(self.read_options, **flags))
        if operation is None:
            assert reply["kind"] == "message.delta" and reply["body"]["state"] == "running", reply
            return
        assert reply["kind"] == "approval.request", reply
        card = reply["body"]
        assert card["host_managed"] and card["details"]["operation"] == operation
        assert not card["details"].get("allow_session")
        return card

    def decide(self, card, choice, expected, **options):
        body = dict({k: card[k] for k in REF}, choice=choice, **options)
        before = len(self.receipts)
        reply = self.rpc("decide", Decide=body)
        assert reply == dict(
            kind="session.result", body=dict(code=expected, accepted=expected == "submitted")
        ), reply
        assert len(self.receipts) == before + int(expected == "submitted")

    def show(self, *items, advance=True):
        # Follow the sanitized 2.43.1 waiting_steps fixture. Non-observed
        # variants below are inputs to the adapter, not claims about Desktop.
        raw = field(4, self.trajectory)
        start = self.count if advance else self.count - len(items)
        for idx, (step, row) in enumerate(items, start):
            raw += field(8, field(1, step) + field(2, idx))
            self.latest = row
        if advance:
            self.count += len(items)
            with sqlite3.connect(self.steps) as db:
                db.execute("UPDATE steps SET status=3 WHERE status=9")
                db.executemany(
                    "INSERT INTO steps VALUES(?,132,9,NULL)", [(i,) for i in range(start, self.count)]
                )
        with sqlite3.connect(self.index) as db:
            db.execute(
                "UPDATE conversation_summaries SET raw_summary=?, step_count=?", (raw, self.count)
            )

def pending(name, call, args, action, target, forced=None, pattern=None, scopes=(), description=None):
    reason = forced["reason"] if forced else None
    pre = forced or dict(decision="allow")
    source = (
        dict(type="TYPE_FORCE_ASK_HOOK", detail=reason) if forced else dict(type="TYPE_DEFAULT_FALLBACK")
    )
    spec = dict(resource=dict(action=action, target=target), triggerSource=source)
    permission = field(1, field(1, action) + field(2, target))
    fired = field(4, pre["decision"])
    if pattern is not None:
        spec.update(
            suggestedPersistPattern=pattern, persistSuggestionType="PERSIST_SUGGESTION_TYPE_SUGGESTED"
        )
        permission += field(2, pattern) + field(3, 1)
    elif forced:
        spec.update(persistSuggestionType="PERSIST_SUGGESTION_TYPE_BLOCKED")
        permission += field(3, 2)
    if forced:
        spec["reason"] = reason
        fired += field(5, reason)
        permission += field(4, reason) + field(6, field(1, 6) + field(2, reason))
    else:
        permission += field(6, field(1, 5))
    if action == "command":
        spec["shellName"] = "zsh"
        permission += field(7, "zsh")
    if scopes:
        spec["approvalScopeFilter"] = list(scopes)
        permission += field(8, bytes({ONCE: 1, SESSION: 2}[s] for s in scopes))
    if description:
        spec["actionDescription"] = description
        permission += field(5, description)
    tool = dict(id=call, name=name, argumentsJson=json.dumps(args))
    generic = {k: (v if isinstance(v, str) else json.dumps(v)) for k, v in args.items()}
    step = (
        field(1, 132)
        + field(4, 9)
        + field(5, field(4, field(1, call) + field(2, name)) + field(34, fired))
    )
    step += field(56, field(21, permission)) + field(140, b"")
    row = dict(
        type="CORTEX_STEP_TYPE_GENERIC",
        status="CORTEX_STEP_STATUS_WAITING",
        metadata=dict(toolCall=tool, preToolHookResults=[pre]),
        generic=dict(args=generic),
        requestedInteraction=dict(permission=spec),
    )
    return step, row
