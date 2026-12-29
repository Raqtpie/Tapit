"""Synthetic 2.43.1 slash catalog and native oneof. No network or model."""
import json
import os
from pathlib import Path
import sqlite3
import sys
import tempfile
import uuid

plugin = Path(__file__).resolve().parents[1]/"plugin"


def uid():
    return str(uuid.uuid4())


def skill(name, **kwargs):
    return dict(info=dict(name=name, type="SLASH_COMMAND_TYPE_SKILL", definitionPath="/PRIVATE/skill.md",
                          modelFacingText="PRIVATE template"), **kwargs)


def deny(fn):
    try:
        result = fn()
    except (ValueError, TimeoutError):
        return
    assert not result, result


os.umask(0o077)
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp).resolve()
    sid, fork, pid, tid = uid(), uid(), uid(), uid()
    code = (plugin/"worker.py").read_text()
    for key, value in dict(SESSION="projects", ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@"+key+"@@", repr(value))
    (root/"worker.py").write_text(code)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w
    from session_access import GENERAL, OUTSIDE
    w.SOURCE = root
    (root/"enabled").write_text("projects")
    (root/"owner").write_text(uid())

    def grant(active=True):
        (root/"scope.json").write_text(json.dumps(dict(
            projects=[dict(id=pid, name="fixture")] if active else [],
            general=dict(id=GENERAL))))
    grant()
    sql = sqlite3.connect(root/"conversation_summaries.db", isolation_level=None)
    sql.execute("""CREATE TABLE conversation_summaries(conversation_id, project_id, source,
                   nesting_depth, killed, step_count, status, last_modified_time, not_fully_idle,
                   raw_summary, workspace_uris, parent_conversation_id)""")
    raw = b"\x22\x24" + tid.encode()
    sql.execute("""INSERT INTO conversation_summaries VALUES(?,?,'',0,0,8,
                   'CASCADE_RUN_STATUS_IDLE',1,0,?,'[]','')""", (sid, pid, raw))
    menu = w.session_commands
    state, project = "completed", pid
    extra = {}
    writes, requests = [], []
    catalog = [
        skill("draft", description="Draft a document", arguments=[
            dict(name="subject", required=True, description="topic")]),
        skill("check"), skill("default", arguments=[dict(name="text", defaultValue="PRIVATE default")]),
        skill("two", arguments=[dict(name="a"), dict(name="b")]),
        dict(info=dict(name="help", type="SLASH_COMMAND_TYPE_SYSTEM")),
        dict(info=dict(name="remove", type="SLASH_COMMAND_TYPE_SYSTEM")),
        skill("hidden", disableSlashCommand=True), skill("model"), skill("login"), skill("/permissions"), skill("bad name"),
        skill("dup"), skill("/DUP"), None,
    ]

    def native(method, payload):
        requests.append(method)
        if method == "GetConversationMetadata":
            assert payload == {"conversationId":sid}
            metadata = dict(rootConversationId=sid, **extra)
            if project != GENERAL:
                metadata.update(projectId=pid, workspaceUris=["file:///fixture"])
            return dict(metadata=metadata, trajectoryId=tid, numSteps=8)
        if method == "GetSlashCommands":
            target = dict(cascadeId=sid)
            if project != GENERAL:
                target.update(projectId=pid, workspaceUris=["file:///fixture"])
            assert target == payload
            if failure == "revoke":
                grant(False)
            return dict(commands=catalog)
        assert method == "SendUserCascadeMessage"
        writes.append(payload)
        if failure == "timeout":
            raise TimeoutError()
        if failure == "ambiguous":
            return {"unexpected":True}
        return {}

    w.native = native
    w.current = lambda _: ("4",state,7,"")
    w.send = lambda *_a, **_kw: sys.exit("unexpected plain message")
    assert w.dispatch({"op":"capabilities"})["read_commands"] is True
    failure = ""

    def listing():
        response = w.dispatch(dict(op="session.commands.read", body=dict(session_id=sid, project=project)))
        assert "PRIVATE" not in json.dumps(response)
        page = response["command_list"]
        assert page["session_id"] == sid and page["project"] == project
        rows = page["items"]
        assert [r["name"] for r in rows] == ["draft","check","default"]
        assert [r["args"] for r in rows] == [True,False,True]
        return [r["id"] for r in rows]

    def run(key, args="", **overrides):
        body = dict(session_id=sid,project=project,confirmed=True,id=key,args=args)
        return w.dispatch(dict(op="session.command", body=dict(body,**overrides)))

    key, other, default = listing()
    deny(lambda:run(key,"test",confirmed=False))
    deny(lambda:run(key,"test",session_id=fork))
    deny(lambda:run(key,"test",project=uid()))
    deny(lambda:run(key,"test",info=catalog[0]["info"]))
    deny(lambda:run(uid(),"test"))
    deny(lambda:run(other,"extra"))
    deny(lambda:run(key,""))
    key = listing()[0]
    with menu.lock:
        old = menu.pending[key]
        menu.pending[key] = (*old[:2], old[2]-301, old[3])
    deny(lambda:run(key,"test"))
    key = listing()[0]
    catalog[0]["info"]["modelFacingText"] = "PRIVATE edited"
    deny(lambda:run(key,"test"))
    key = listing()[0]
    sql.execute("UPDATE conversation_summaries SET last_modified_time=2")
    deny(lambda:run(key,"test"))
    key = listing()[0]
    state = "running"
    deny(lambda:run(key,"test"))
    state = "completed"
    key = listing()[0]
    failure = "revoke"
    deny(lambda:run(key,"test"))
    grant()
    failure = ""
    key = listing()[0]
    extra = {"parentConversationId":fork}
    deny(lambda:run(key,"test"))
    extra = {}
    key = listing()[0]
    sql.execute("UPDATE conversation_summaries SET not_fully_idle=1")
    deny(lambda:run(key,"test"))
    sql.execute("UPDATE conversation_summaries SET not_fully_idle=0")
    assert not writes

    key = listing()[0]
    with w.operations.enter(("turn", sid)) as acquired:
        assert acquired
        deny(lambda:run(key, "目标"))
    result = run(key,"目标")
    assert result["command_result"] == dict(id=key,session_id=sid,project=project,started=True)
    assert writes == [dict(cascadeId=sid, clientMessageId=key, propagateError=True, items=[
        dict(item=dict(slashCommand=dict(info=catalog[0]["info"],argumentValues={"subject":"目标"})))])]
    deny(lambda:run(key,"目标"))
    assert w.submissions.read(sid)["structured"] is True
    assert "目标" not in w.submissions.path(sid).read_text()
    for failure in ("timeout","ambiguous"):
        w.submissions.path(sid).unlink()
        key = listing()[1]
        deny(lambda:run(key))
        deny(lambda:run(key))
        assert w.submissions.read(sid)["structured"] is True
    assert len(writes) == 3
    w.submissions.path(sid).unlink()
    project, failure = GENERAL, ""
    sql.execute("UPDATE conversation_summaries SET project_id=?", (OUTSIDE,))
    default = listing()[2]
    assert run(default)["command_result"]["project"] == GENERAL
    assert writes[-1]["items"][0]["item"]["slashCommand"]["argumentValues"] == {"text":"PRIVATE default"}
    sql.close()
    print("PASS scoped skill discovery, stale/revoked targets, native arguments and no replay")
