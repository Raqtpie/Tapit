"""Offline Desktop host. Only this fixture writes its temporary synthetic index."""
import json
from pathlib import Path
import sqlite3
import sys
import tempfile
import uuid
from unittest.mock import patch


def uid():
    return str(uuid.uuid4())


def summary(tid, mode=0, archived=False, extra=b""):
    ann = bytes([0x98, 1, mode, 0x20, int(archived)])
    return b"\x22\x24" + tid.encode() + b"\x7a" + bytes([len(ann)]) + ann + extra


plugin = Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp).resolve()
    code = (plugin/"worker.py").read_text()
    for k, v in dict(SESSION="projects", ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@"+k+"@@", repr(v))
    (root/"worker.py").write_text(code)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w

    w.SOURCE = root
    (root/"enabled").write_text("projects")
    (root/"owner").write_text(uid())
    project, blocked = uid(), uid()
    named = dict(id=project, name="fixture", can_create=True)
    scope = dict(projects=[named, dict(id=blocked, name="read", can_create=False)],
                 general=dict(id="@general", can_create=True),
                 permission_switch=True, permission_modes=["review", "auto", "turbo"])

    def grant(**update):
        (root/"scope.json").write_text(json.dumps(dict(scope, **update)))

    grant()
    sql = sqlite3.connect(root/"conversation_summaries.db", isolation_level=None)
    sql.execute("""CREATE TABLE conversation_summaries(conversation_id, project_id, title, source,
                   nesting_depth, killed, step_count, status, last_modified_time, not_fully_idle,
                   raw_summary, workspace_uris, parent_conversation_id)""")
    states, calls, writes, sends = {}, [], [], []
    failure = ""

    def insert(pid):
        sid, tid = uid(), uid()
        states[sid] = (pid, tid)
        sql.execute("""INSERT INTO conversation_summaries VALUES(?,?,'fixture','',0,0,0,
                    'CASCADE_RUN_STATUS_IDLE',1,0,?,'[]','')""", (sid, pid, summary(tid)))
        return sid

    def update(sid, **values):
        for key, value in values.items():
            sql.execute("UPDATE conversation_summaries SET "+key+"=? WHERE conversation_id=?", (value, sid))

    def host(method, payload):
        calls.append(method)
        if method == "ReadProjects":
            assert payload == {"ids": [project]}
            return dict(projects=[named])
        if method == "GetCascadeModelConfigData":
            return dict(clientModelConfigs=[dict(modelId="sample", modelOrAlias={"model": "MODEL"})])
        if method == "StartCascade":
            assert "text" not in payload and "permission" not in payload
            return dict(cascadeId=insert(payload.get("projectEnvConfig", {}).get("projectId", "")))
        if method == "GetConversationMetadata":
            sid = payload["conversationId"]
            pid, tid = states[sid]
            result = dict(metadata=dict(rootConversationId=sid, projectId=pid), trajectoryId=tid)
            if failure == "child":
                result["metadata"]["parentConversationId"] = uid()
            if failure == "moved":
                result["trajectoryId"] = uid()
            if failure == "race" and calls.count(method) == 2:
                update(sid, not_fully_idle=1)
            return result
        sid = payload["cascadeId"]
        _, tid = states[sid]
        writes.append((method, sid))
        if failure == "timeout":
            raise TimeoutError()
        if method == "DeleteCascadeTrajectory":
            assert payload == {"cascadeId": sid}
            sql.execute("DELETE FROM conversation_summaries WHERE conversation_id=?", (sid,))
            return {}
        assert method == "UpdateConversationAnnotations"
        ann = payload["annotations"]
        assert payload == dict(cascadeId=sid, mergeAnnotations=True, annotations=ann)
        if "archived" in ann:
            assert ann == {"archived": True}
            update(sid, raw_summary=summary(tid, archived=True))
        else:
            assert set(ann) == {"permissionPreset"}
            tag = {"AGENT_PERMISSION_PRESET_DEFAULT": 1, "AGENT_PERMISSION_PRESET_AUTO": 6,
                   "AGENT_PERMISSION_PRESET_TURBO": 3}[ann["permissionPreset"]]
            if failure != "no_publish":
                update(sid, raw_summary=summary(tid, tag))
        return {}

    def send(sid, text, model, base):
        assert (model, base) == ("sample", "new")
        assert calls[-1] == "GetConversationMetadata" and calls.count("StartCascade") == 1
        assert calls.count("GetConversationMetadata") == 2
        assert w.root_row(sid)[3] == summary(states[sid][1], {"review":1, "auto":6, "turbo":3}[text])
        sends.append(sid)
        return True

    w.native, w.send = host, send

    def dispatch(op, **body):
        return w.dispatch(dict(op=op, body=body))

    def start(mode, target=project):
        calls.clear()
        return dispatch("start.preset", agent="agy", permission=mode, text=mode, project=target, model="sample")

    def listing():
        snapshot = dispatch("list", agent="agy")["snapshot"]
        return {item["id"]: item for item in snapshot["sessions"]}

    def manage(sid, action, pid=project, confirm=True):
        return dispatch("session.manage", session_id=sid, project=pid, confirmed=confirm, action=action)

    def deny(fn, *args):
        try:
            result = fn(*args)
        except (ValueError, TimeoutError):
            return
        assert not result, result

    caps = dispatch("capabilities")
    assert caps["archive"] and caps["delete"] and caps["start_presets"]
    for item in dispatch("list", agent="agy")["snapshot"]["projects"]:
        assert item.get("start_permissions") == (scope["permission_modes"] if item["can_create"] else None)
    grant(permission_modes=["review"])
    deny(start, "turbo")
    assert not calls
    grant(permission_switch=False)
    assert not dispatch("capabilities")["start_presets"]
    deny(start, "review")
    assert not calls
    grant()
    for mode in scope["permission_modes"]:
        assert start(mode)["created"]["id"] == sends[-1]
    general = start("review", "@general")["created"]["id"]
    assert general == sends[-1]
    for failure in ("child", "moved", "race", "timeout", "no_publish"):
        before = len(writes)
        with patch.object(w.time, "monotonic", side_effect=range(0, 1000, 5)):
            try:
                start("auto")
            except w.LinkFailure as exc:
                assert exc.not_submitted
            else:
                raise AssertionError(failure)
        assert len(sends) == 4 and len(writes) <= before + 1
    failure = ""
    print("PASS pre-send native preset verification, three modes, general, revoked grant, no replay or fallback")

    sid = insert(project)
    tid = states[sid][1]
    before = len(writes)
    deny(manage, sid, "archive")  # no listing yet
    for bad in (dict(not_fully_idle=1), dict(status="CASCADE_RUN_STATUS_RUNNING"),
                dict(parent_conversation_id=uid()), dict(source="cli"), dict(killed=1),
                dict(raw_summary=summary(tid, extra=b"\x42\x01a")),
                dict(raw_summary=summary(tid, extra=b"\xd8\x01\x01")),
                dict(raw_summary=summary(tid, archived=True))):
        key = next(iter(bad))
        old = sql.execute("SELECT "+key+" FROM conversation_summaries WHERE conversation_id=?", (sid,)).fetchone()[0]
        update(sid, **bad)
        assert not listing().get(sid, {}).get("can_archive")
        deny(manage, sid, "delete")
        update(sid, **{key: old})
    assert listing()[sid]["can_delete"]
    deny(manage, sid, "delete", project, False)
    deny(manage, sid, "archive", blocked)
    assert listing()[sid]["can_archive"]
    update(sid, last_modified_time=2)
    deny(manage, sid, "delete")
    listing()
    with patch.object(w.time, "monotonic", return_value=w.time.monotonic()+121):
        deny(manage, sid, "delete")
    listing()
    failure = "moved"
    deny(manage, sid, "delete")
    failure = ""
    assert len(writes) == before
    listing()
    assert manage(sid, "archive") == dict(managed=True, id=sid, project=project)
    assert sid not in listing()
    deny(manage, sid, "archive")
    assert manage(general, "delete", "@general")["managed"] and general not in listing()
    deny(manage, general, "delete", "@general")
    failure = "timeout"
    lost = insert(project)
    listing()
    deny(manage, lost, "delete")
    assert "can_delete" not in listing()[lost]
    deny(manage, lost, "delete")
    assert len(writes) == before + 3
    failure = ""
    for pid in (project, "", w.OUTSIDE):
        one = insert(pid)
        with patch.object(w, "SID", one):
            items = listing()
            assert set(items) == {one} and items[one]["can_archive"]
            assert items[one]["project"] == (project if pid == project else "")
            target = items[one]["project"] or "@general"
            deny(manage, lost, "delete")
            assert manage(one, "archive", target)["project"] == target
    one = insert("")
    update(one, workspace_uris='["file:///fixture"]')
    with patch.object(w, "SID", one):
        assert "can_archive" not in listing()[one]
        deny(manage, one, "archive", "@general")
    print("PASS native archive/delete verification, stale state, pending, remote, wrong scope and lost acknowledgement")

    # The helper can establish identity, but it does not provide a live
    # trajectory or a step count. Never treat missing data as "empty".
    import link_rpc
    import session_actions

    def metadata(args, timeout, limit):
        path, name, sid = args
        assert (path, name) == ("/fixture/agentapi", "get-conversation-metadata")
        calls.append(name)
        pid, tid = states[sid]
        meta = dict(rootConversationId=sid, projectId=pid, nestingDepth=0, parentConversationId="")
        result = dict(metadata=meta)
        if failure == "wrong_root":
            meta["rootConversationId"] = uid()
        if failure == "wrong_project":
            meta["projectId"] = blocked
        if failure == "child":
            meta["parentConversationId"] = uid()
        if failure == "remote":
            meta["remoteControlDetails"] = {}
        if failure == "allocated":
            result["numSteps"] = 1
        if failure == "trajectory":
            result["trajectoryId"] = uid()
        if failure == "busy":
            update(sid, not_fully_idle=1)
        if failure == "stale":
            update(sid, raw_summary=summary(tid, extra=b"\\x10\\x01"))
        if failure == "has_steps":
            (root/"conversations").mkdir(exist_ok=True)
            with sqlite3.connect(root/"conversations"/(sid+".db")) as trace:
                trace.execute("CREATE TABLE steps(idx)")
                trace.execute("INSERT INTO steps VALUES(0)")
        if failure == "refusal":
            raise link_rpc.LinkFailure("host_rejected")
        if failure == "damaged":
            return '{"response": {}, "response": {}}'
        if failure == "timeout":
            raise link_rpc.LinkFailure("host_timeout")
        if failure == "embedded_error":
            return json.dumps(dict(error="host rejected", response=dict(conversationMetadata=result)))
        return json.dumps(dict(response=dict(conversationMetadata=result)))

    with patch.object(session_actions, "metadata_tool", return_value="/fixture/agentapi"), \
         patch.object(link_rpc, "_agentapi_output", side_effect=metadata), patch.object(w, "send", return_value=True) as submit:
        for pid in (project, "@general"):
            for failure in ("", "wrong_root", "wrong_project", "child", "remote", "allocated",
                            "trajectory", "busy", "stale", "has_steps", "refusal", "damaged",
                            "timeout", "embedded_error"):
                calls.clear()
                submit.reset_mock()
                try:
                    result = dispatch("start", agent="agy", text="test", model="sample", project=pid)
                except w.LinkFailure as exc:
                    assert failure and exc.not_submitted and not submit.called, failure
                else:
                    assert not failure and result["created"]["project"] == pid, failure
                    submit.assert_called_once_with(result["created"]["id"], "test", "sample", base="new")
                assert calls.count("StartCascade") == calls.count("get-conversation-metadata") == 1
                assert "GetConversationMetadata" not in calls
    print("PASS agentapi root reads, independent empty proof and single-attempt delivery")
    sql.close()
