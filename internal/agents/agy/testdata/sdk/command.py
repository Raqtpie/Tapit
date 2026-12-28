"""Optional, denial-only contract check for google-antigravity 0.1.24.

Run in an isolated Python installation with -IB. This fixture never attaches
to a desktop or an existing conversation. The sole endpoint is a fixed local
response generator. Every permission result is a refusal.
"""
import asyncio
from http.server import BaseHTTPRequestHandler, HTTPServer
from importlib.metadata import version
import json
import os
from pathlib import Path
import sys
import tempfile
import threading
from unittest.mock import patch


class Model(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        assert self.path == "/v1/chat/completions"
        size = int(self.headers["Content-Length"])
        assert 0 < size <= 2**20
        request = json.loads(self.rfile.read(size))
        self.server.models.append(request["model"])
        if len(self.server.models) == 1:
            args = dict(CommandLine="tapit_nonexistent_fixture", WaitMsBeforeAsync=1000,
                        toolSummary="Offline refusal test")
            call = dict(index=0, id="fixture-tool-id", type="function",
                        function=dict(name="run_command", arguments=json.dumps(args)))
            delta, finish = dict(role="assistant", tool_calls=[call]), "tool_calls"
        else:
            for msg in request.get("messages", []):
                if msg.get("role") == "tool":
                    text = str(msg.get("content","")).lower()
                    self.server.denied |= any(word in text for word in ("blocked", "denied", "reject"))
            delta, finish = dict(role="assistant", content="done"), "stop"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Connection", "close")
        self.end_headers()
        for data, end in ((delta,None), ({},finish)):
            frame = dict(id="fixture", object="chat.completion.chunk", created=1700000000,
                         model=request["model"], choices=[dict(index=0, delta=data, finish_reason=end)])
            self.wfile.write(b"data: "+json.dumps(frame).encode()+b"\n\n")
        self.wfile.write(b"data: [DONE]\n\n")


async def exercise(root, server, via_hook):
    from google.antigravity import Agent, LocalOpenAIAgentConfig, types
    from google.antigravity.hooks import on_interaction, policy, pre_tool_call_decide, post_tool_call
    from google.antigravity.connections.local.event_processor import LocalHarnessEventProcessor as Processor
    from google.antigravity.proto.localharness_pb2 import StepUpdate
    sys.path.insert(0,str(Path(__file__).resolve().parent))
    from deny import observe_via_bridge
    asked, finish = asyncio.Event(), asyncio.Event()
    calls, interactions = [], []
    requests, steps, blocked = [], [], []
    original = Processor.process_event

    async def observe(processor, event):
        # Observe typed SDK events in this test only. No transport interception,
        # raw request logging or session credentials. Never allow the SDK's
        # separate confirmation handler to answer a waiting step.
        if event.HasField("step_update"):
            row = event.step_update
            steps.append((row.step_index,StepUpdate.State.Name(row.state)))
            if row.HasField("tool_confirmation_request"):
                blocked.append("confirmation")
                raise AssertionError("unexpected tool confirmation")
        if event.HasField("policy_decision_request"):
            requests.append(("policy",event.policy_decision_request.tool_args))
        if event.HasField("call_hook_request") and event.call_hook_request.HasField("pre_tool_args"):
            requests.append(("hook",event.call_hook_request.pre_tool_args))
        return await original(processor, event)

    async def refuse(call, reason=""):
        calls.append(call)
        asked.set()
        try:
            await asyncio.wait_for(finish.wait(), 7)
        except asyncio.TimeoutError:
            pass
        return False

    @pre_tool_call_decide
    async def refuse_before_tool(call):
        await refuse(call)
        return types.HookResult(allow=False, message="Denied by isolated fixture")

    @post_tool_call
    async def unexpected_result(*args):
        blocked.append("unexpected execution")

    @on_interaction
    async def question(*args):
        interactions.append(True)
        return None

    config = LocalOpenAIAgentConfig(
        model="offline-a", base_url=f"http://127.0.0.1:{server.server_port}/v1",
        workspaces=[str(root/"work")], app_data_dir=str(root/"app"), save_dir=str(root/"save"),
        capabilities=types.CapabilitiesConfig(
            enable_subagents=False, enabled_tools=[types.BuiltinTools.RUN_COMMAND],
            run_command_config=types.RunCommandConfig(enable_daemons=False, enable_sandbox=True, timeout_seconds=1)),
        policies=[policy.deny("*")]+([] if via_hook else [policy.ask_user("run_command",handler=refuse)]),
        hooks=[question,unexpected_result]+([refuse_before_tool] if via_hook else []),
        tools=[], subagents=[], skills_paths=[], mcp_servers=[])
    async def check(agent):
        async def consume(prompt):
            response = await agent.chat(prompt)
            await response.resolve()

        pending = asyncio.create_task(consume("Offline refusal fixture"))
        try:
            await asyncio.wait_for(asked.wait(), 8)
            assert not pending.done()
            call, = calls
            assert call.name == "run_command" and call.args["CommandLine"] == "tapit_nonexistent_fixture"
            (kind, raw), = requests
            assert raw.call_id == "fixture-tool-id" and raw.tool_name == "run_command"
            assert raw.trajectory_id and raw.HasField("step_index")
            assert set(json.loads(raw.arguments_json)) == {"CommandLine","WaitMsBeforeAsync"}
            if via_hook:
                assert kind == "hook" and call.id==raw.call_id
                assert call.step_id==f"{raw.trajectory_id}:{raw.step_index}"
                await asyncio.to_thread(observe_via_bridge, root, call)
            else:
                assert kind == "policy" and call.id is None and call.step_id is None
            assert not any("WAITING" in str(step.status) for step in agent.conversation.history)
        finally:
            finish.set()
            await asyncio.wait_for(pending, 8)
        assert server.denied and not interactions and not blocked
        assert not any("WAITING" in state for _,state in steps)
        error_step, = [idx for idx,state in steps if state=="STATE_ERROR"]
        print(f"{kind} callback_id={bool(call.id)} event_index={raw.step_index} error_index={error_step} "
              "desktop_permission=False waiting=False result=refused")
        config.model = "offline-b"
        await asyncio.wait_for(consume("Offline follow-up"), 8)
        assert server.models == ["offline-a"]*3
        assert len(calls)==len(requests)==1 and not interactions and not blocked

    with patch.object(Processor,"process_event",observe):
        async with Agent(config) as agent:
            await check(agent)


def run(via_hook):
    with tempfile.TemporaryDirectory() as tmp, HTTPServer(("127.0.0.1",0), Model) as server:
        root, previous = Path(tmp).resolve(), Path.cwd()
        os.environ.clear()
        os.environ.update(HOME=str(root), TMPDIR=str(root), PATH="/usr/bin:/bin", NO_PROXY="127.0.0.1")
        (root/"work").mkdir()
        os.chdir(root/"work")
        server.models, server.denied = [], False
        runner = threading.Thread(target=server.serve_forever, daemon=True)
        runner.start()
        try:
            asyncio.run(asyncio.wait_for(exercise(root, server, via_hook),30))
        finally:
            server.shutdown()
            runner.join(2)
            os.chdir(previous)

if __name__ == "__main__":
    if not sys.flags.isolated or not __debug__ or version("google-antigravity") != "0.1.24":
        raise RuntimeError("Use Python -IB with the isolated google-antigravity 0.1.24 distribution")
    os.umask(0o077)
    run(False)
    run(True)
    print("PASS isolated SDK policy and pre-tool refusals, synthetic Unix bridge, unchanged running model")
