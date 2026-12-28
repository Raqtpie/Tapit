"""Synthetic desktop question interactions. No AGY process or network."""
import copy
from concurrent.futures import ThreadPoolExecutor
import io
import json
from pathlib import Path
import socket
import sqlite3
import sys
import tempfile
import threading
import uuid
from unittest.mock import patch


def varint(n):
    return bytes([n]) if n < 128 else bytes([128 | (n & 127)]) + varint(n >> 7)


def field(key, value):
    if type(value) is int:
        return varint(key << 3) + varint(value)
    return varint((key << 3) | 2) + varint(len(value)) + value


sid, trajectory, project = [str(uuid.uuid4()) for _ in range(3)]
tool = field(1, b"private-call") + field(2, b"ask_question")


def summary(index=5, request=None, kind=138, generic=False):
    spec = field(22, field(1, field(1, b"question"))) if request is None else request
    step = field(1, kind) + field(4, 9) + field(5, field(4, tool)) + field(56, spec)
    if generic:
        step += field(140, b"")
    return field(4, trajectory.encode()) + field(8, field(1, step) + field(2, index))


plugin = Path(__file__).resolve().parents[1] / "plugin"
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp).resolve()
    code = (plugin / "worker.py").read_text()
    for key, value in dict(SESSION="projects", ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@" + key + "@@", repr(value))
    (root / "worker.py").write_text(code)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w
    from bridge_ipc import UnixServer
    from native_question import NativeQuestions, entries
    w.SOURCE = root
    (root / "enabled").write_text("projects")
    (root / "scope.json").write_text(json.dumps(dict(projects=[dict(id=project, name="fixture", can_create=False)])))
    index = root / "conversation_summaries.db"
    with sqlite3.connect(index) as db:
        db.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,
            nesting_depth,killed,step_count,status,last_modified_time,not_fully_idle,raw_summary)""")
        db.execute("INSERT INTO conversation_summaries VALUES(?,?,'test','',0,0,6,'CASCADE_RUN_STATUS_RUNNING',1,1,?)",
                   (sid, project, summary()))
    (root / "conversations").mkdir()
    with sqlite3.connect(root / "conversations" / (sid + ".db")) as db:
        db.execute("CREATE TABLE steps(idx,step_type,status,step_payload)")
        db.execute("INSERT INTO steps VALUES(3,14,3,NULL),(4,15,3,NULL),(5,138,9,NULL)")

    def update(raw, pid=project):
        with sqlite3.connect(index) as db:
            db.execute("UPDATE conversation_summaries SET project_id=?, raw_summary=?", (pid, raw))

    questions = [
        dict(question="地点？", options=[dict(id="x-9", text="山"), dict(id="x-7", text="湖")]),
        dict(question="活动？", isMultiSelect=True,
             options=[dict(id="a", text="散步"), dict(id="b", text="喝茶")]),
        dict(question="补充？"),
    ]
    interaction = dict(askQuestion=dict(questions=questions))
    step = dict(type="CORTEX_STEP_TYPE_ASK_QUESTION", status="CORTEX_STEP_STATUS_WAITING",
                metadata=dict(toolCall=dict(id="private-call", name="ask_question", argumentsJson="PRIVATE")),
                requestedInteraction=interaction)
    info = dict(trajectoryId=trajectory, numSteps=6)
    attempts, queries = [], []
    fail = False

    def native(method, params):
        if method == "GetCascadeModelConfigData":
            return {}
        queries.append(method)
        if method == "GetConversationMetadata":
            assert params == dict(conversationId=sid)
            return info
        if method == "GetCascadeTrajectorySteps":
            assert params == dict(cascadeId=sid, stepOffset=5, disableRehydration=True)
            return dict(steps=[step])
        assert method == "HandleCascadeUserInteraction"
        attempts.append(params)
        if fail:
            raise TimeoutError()
        return {}

    w.native = native

    def dispatch(op, **body):
        return w.dispatch(dict(op=op, body=body))

    def read(include=True):
        return dispatch("read", session_id=sid, include_question=include).get("question")

    answers = [dict(id="q2", selected=[], custom="早上"), dict(id="q0", selected=[1]),
               dict(id="q1", selected=[1, 0], custom="拍照")]

    def submit(card, **overrides):
        body = {k: v for k, v in card.items() if k != "questions"}
        body.update(dict(answers=answers))
        body.update(overrides)
        return dispatch("question.answer", **body)

    stale = {"unavailable": True}
    caps = dispatch("capabilities")
    assert caps["questions"] and not caps["write"]
    assert dispatch("list", agent="agy", include_activity=True)["snapshot"]["sessions"][0]["activity"] == "pending"
    assert read(False) is None and not queries
    card = read()
    assert read() == card and card["turn_id"] == "3"
    assert not any(key in json.dumps(card) for key in ("PRIVATE", "private-call", "x-9", trajectory))
    assert [q["multiple"] for q in card["questions"]] == [False, True, False]
    assert all(q["allow_custom"] for q in card["questions"])
    assert card["questions"][0]["options"] == [dict(label="山"), dict(label="湖")]
    assert card["questions"][2]["options"] == []
    for key in ("question_id", "session_id", "turn_id", "instance_id", "call_id"):
        assert submit(card, **{key: "stale"}) == stale
    assert submit(card, choice="once") == stale
    for bad in ([], answers[:2], [answers[0]] * 3):
        assert submit(card, answers=bad) == stale
    for bad in (dict(selected=[]), dict(selected=[-1]), dict(selected=[2]), dict(selected=[False]),
                dict(selected=[0, 1]), dict(selected=[1], custom="other"), dict(selected=[], custom=" "),
                dict(selected=[], custom="a"*2001), dict(selected=[], custom="a\u202eb"),
                dict(selected=[], custom=5), dict(selected=[0], permission={"allow": True})):
        assert submit(card, answers=[answers[0], dict(id="q0", **bad), answers[2]]) == stale
    for bad in (dict(selected=[1, 1]), dict(selected=[1], custom=" 喝茶 ")):
        assert submit(card, answers=[*answers[:2], dict(id="q1", **bad)]) == stale
    assert not attempts and read() == card

    # Stale anchors, cross-project movement and a desktop answer withdraw the card.
    update(summary(), str(uuid.uuid4()))
    assert submit(card) == stale
    update(summary())
    card = read()
    with patch.dict(info, {"numSteps": 7}):
        assert submit(card) == stale
    card = read()
    with patch.dict(questions[0]["options"][1], {"id": "replacement"}):
        assert submit(card) == stale
    card = read()
    with patch.object(w, "pending_summary", side_effect=[summary(), summary(request=field(22, b"changed"))]):
        assert submit(card) == stale
    card = read()
    with patch.object(w, "pending_summary", side_effect=[summary(), None]):
        assert submit(card) == stale
    card = read()
    update(None)
    assert read() is None and submit(card) == stale
    for raw in (summary(3), summary()+summary(), b"invalid", summary(kind=132),
                summary(request=field(21, b"permission")), summary(request=field(22, b"x")+field(21, b"x")),
                summary(request=field(22,b"x")+field(3,b"")),summary(request=field(3,b"")+field(22,b"x"))):
        update(raw)
        assert read() is None
    update(summary())
    for change in (dict(status="CORTEX_STEP_STATUS_DONE"), dict(type="CORTEX_STEP_TYPE_GENERIC"),
                   dict(runCommand={"commandLine":"printf x"}),
                   dict(completedInteractions=[{}]), dict(requestedInteraction=dict(permission={})),
                   dict(requestedInteraction=dict(interaction, permission={})),
                   dict(metadata={"toolCall": {"id": "private-call", "name": "write_file"}})):
        with patch.dict(step, change):
            assert read() is None
    for change in (dict(question=" "), dict(selectedOptionIds=["x-9"]), dict(skipped=True),
                   dict(writeInResponse="done"), dict(isMultiSelect=1), dict(authorization="private"),
                   dict(options=[dict(id="a", text="x"), dict(id="a", text="y")]),
                   dict(options=[dict(id="a", text="x"), dict(id="b", text=" x ")])):
        with patch.dict(questions[0], change):
            assert read() is None
    # The live Desktop path wraps the same native permission-independent
    # question in GENERIC. Never turn a lookalike command or a stale payload
    # into an answer request.
    generic = dict(type="CORTEX_STEP_TYPE_GENERIC", generic=dict(
        args={"questions": "opaque"}, result={"payload": {"@type": "type.googleapis.com/exa.cortex.core.tools.AskQuestion", **interaction["askQuestion"]}}))
    update(summary(kind=132,generic=True))
    with patch.dict(step, generic):
        d = read()
        assert d and len(d["questions"]) == 3 and d["questions"][1]["multiple"]
        for change in (
            dict(generic=dict(result={"payload":dict(questions=questions[:1])})),
            dict(generic=dict(result={"payload":dict(questions=questions)})),
            dict(generic=dict(result={"payload":{"@type":"type.googleapis.com/exa.cortex.core.tools.Command", "questions":questions}})),
            dict(generic=dict(args={"questions":"not enough"})),
            dict(runCommand={}), dict(askQuestion={}),
            dict(requestedInteraction=dict(interaction,permission={})),
            dict(metadata=dict(toolCall=dict(id="private-call",name="ask_question",originalName="write_file"))),
        ):
            with patch.dict(step, change):
                assert read() is None
        update(summary(kind=132,generic=True,request=field(21,b"permission")))
        assert read() is None
    update(summary())
    assert entries(dict(questions=questions*3)) is None and not attempts

    # Two clients can see one card. An orphaned worker instance cannot answer it.
    old = read()
    w.native_questions = NativeQuestions(root, w.field)
    card = read()
    assert card["instance_id"] != old["instance_id"] and submit(old) == stale
    other = copy.deepcopy(card)
    assert submit(card) is True
    assert read() is None and submit(other) == stale and len(attempts) == 1
    reply = attempts[0]
    assert reply["cascadeId"] == sid and reply["interaction"]["trajectoryId"] == trajectory
    assert reply["interaction"]["stepIndex"] == 5 and "permission" not in reply["interaction"]
    actual = reply["interaction"]["askQuestion"]["responses"]
    assert actual == [dict(question="地点？", selectedOptionIds=["x-7"]),
                      dict(question="活动？", selectedOptionIds=["b", "a"], writeInResponse="拍照"),
                      dict(question="补充？", writeInResponse="早上")]
    w.native_questions = NativeQuestions(root, w.field)
    assert read() is None
    # A distinct native call, even with identical visible questions, is independent.
    tool = field(1, b"next") + field(2, b"ask_question")
    step["metadata"]["toolCall"]["id"] = "next"
    update(summary())
    card = read()
    assert card and submit(other) == stale
    fail = True
    try:
        submit(card)
    except TimeoutError:
        pass
    else:
        raise AssertionError("unexpected acknowledgement")
    assert submit(card) == stale and read() is None and len(attempts) == 2
    markers = list(root.glob("answered-*"))
    assert len(markers) == 2 and all(not f.read_bytes() for f in markers)

    # Force two contenders past validation together. Only one may claim this call.
    fail = False
    tool = field(1, b"race") + field(2, b"ask_question")
    step["metadata"]["toolCall"]["id"] = "race"
    update(summary())
    card = read()
    gate = threading.Barrier(2)
    def concurrent_host(method, params):
        result = native(method, params)
        if method == "GetCascadeTrajectorySteps":
            gate.wait(timeout=5)
        return result
    with patch.object(w, "native", concurrent_host), ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(submit, [card, copy.deepcopy(card)]))
    assert results.count(True) == results.count(stale) == 1 and len(attempts) == 3

    # A phone may disconnect after reading a card or before receiving the
    # acknowledgement. Use the production IPC for independent reconnects.
    def rpc(op, body, drop=False):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as client:
            client.settimeout(3)
            client.connect(str(w.SOCKET))
            client.sendall(json.dumps(dict(op=op, body=body)).encode() + b"\n")
            if drop:
                return
            with client.makefile("rb") as reader:
                return json.loads(reader.readline())

    def new_call(name):
        global tool
        tool = field(1, name.encode()) + field(2, b"ask_question")
        step["metadata"]["toolCall"]["id"] = name
        update(summary())

    fetch = dict(session_id=sid, include_question=True)
    def latest():
        return rpc("read", fetch)["data"].get("question")

    def answer_for(card, values):
        return dict({k:v for k,v in card.items() if k != "questions"}, answers=values)

    with UnixServer(w.SOCKET, w.Bridge) as server:
        runner = threading.Thread(target=server.serve_forever, kwargs=dict(poll_interval=.01), daemon=True)
        runner.start()
        try:
            new_call("socket")
            card = latest()
            assert latest() == card and "delta" in rpc("read", dict(session_id=sid))["data"]
            boundary = "甲"*666 + "ab"
            values = [dict(id="q0", selected=[], custom=boundary), dict(id="q1", selected=[0, 1]), answers[0]]
            payload = answer_for(card, values)
            for failure in (dict(side_effect=TimeoutError()), dict(side_effect=ValueError()),
                            dict(return_value=False), dict(side_effect=[info, ConnectionResetError()])):
                for action, body in (("read", fetch), ("question.answer", payload)):
                    with patch.object(w, "native", **failure):
                        result = rpc(action, body)
                        assert result["ok"] is False and result["error"] in ("host_unavailable", "host_timeout")
                    assert latest() == card and len(attempts) == 3
            with patch.dict(values[0], custom=boundary+"c"):
                assert rpc("question.answer", payload)["data"] == stale
            assert len(attempts) == 3 and latest() == card

            applied = threading.Event()
            def dropped_reply(method, params):
                reply = native(method, params)
                if method == "HandleCascadeUserInteraction":
                    applied.set()
                return reply
            with patch.object(w, "native", dropped_reply):
                rpc("question.answer", payload, drop=True)
                assert applied.wait(2)
            assert attempts[-1]["interaction"]["askQuestion"]["responses"] == [
                dict(question="地点？", writeInResponse=boundary),
                dict(question="活动？", selectedOptionIds=["a", "b"]),
                dict(question="补充？", writeInResponse="早上")]
            assert latest() is None and rpc("question.answer", payload)["data"] == stale
            w.native_questions = NativeQuestions(root, w.field)
            assert latest() is None and rpc("question.answer", payload)["data"] == stale
            assert len(attempts) == 4

            # Late withdrawal from an unrelated older read cannot clear the new card.
            new_call("old")
            prior = latest()
            started, resume = threading.Event(), threading.Event()
            def paused(*args):
                started.set()
                assert resume.wait(3)
                return None
            with ThreadPoolExecutor(max_workers=1) as pool:
                with patch.object(w.native_questions, "inspect", paused):
                    pending = pool.submit(rpc, "read", fetch)
                    assert started.wait(2)
                new_call("new")
                card = latest()
                resume.set()
                assert pending.result(timeout=2) == {"ok":False,"error":"host_unavailable"}
            assert latest() == card and card != prior
            assert rpc("question.answer", answer_for(prior, values))["data"] == stale
            with patch.dict(step, completedInteractions=[{}]):
                assert latest() is None
                assert rpc("question.answer", answer_for(card, values))["data"] == stale
            assert len(attempts) == 4

            new_call("custom-multiple")
            values[1] = dict(id="q1", selected=[], custom="打球")
            payload = answer_for(latest(), values)
            assert rpc("question.answer", payload)["ok"] and latest() is None
            assert len(attempts) == 5
            assert attempts[-1]["interaction"]["askQuestion"]["responses"][1] == dict(
                question="活动？", writeInResponse="打球")
        finally:
            server.shutdown()
            runner.join(2)

    # A remote ask_question may reach the host. Never grant a tool permission.
    env = {"__file__": str(root/"testhook.py")}
    exec(compile((plugin/"hook.py").read_text().split("try:\n    print(json.dumps(handle()))")[0],
                 "testhook", "exec"), env)
    w.atomic(w.submission(sid), dict(hash=w.hashlib.sha256(b"remote").hexdigest(), base="3", at=w.time.time()))
    for name, expected in (("ask_question", {}), ("run_command", {}), ("write_file", {})):
        event = dict(hookEventName="PreToolUse", conversationId=sid, lastUserInput="remote", toolCall=dict(name=name))
        with patch.object(sys, "stdin", io.StringIO(json.dumps(event))):
            assert env["handle"]() == expected
    print("PASS explicit AGY questions, live scope, ordered responses, desktop withdrawal, reconnect and one-shot submission")
