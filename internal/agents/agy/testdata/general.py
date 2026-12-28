"""Offline general-chat scope tests. All native operations and sends are fake."""
import json
import sqlite3
import sys
import tempfile
import uuid
from pathlib import Path
from unittest.mock import patch


def uid():
    return str(uuid.uuid4())


def unexpected(*args, **kwargs):
    raise AssertionError("unexpected host action")


plugin = Path(__file__).resolve().parents[1] / "plugin"
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp).resolve()
    code = (plugin / "worker.py").read_text()
    for key, value in dict(SESSION="projects", ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@" + key + "@@", repr(value))
    (root / "worker.py").write_text(code)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w
    w.SOURCE = root
    w.send = w.current = unexpected
    w.native = lambda method, params: {} if method == "GetCascadeModelConfigData" else unexpected()
    w.time.sleep = lambda _: None
    owner, project, existing, private = uid(), uid(), uid(), uid()
    (root / "owner").write_text(owner)
    (root / "enabled").write_text("projects")
    index = root / "conversation_summaries.db"
    with sqlite3.connect(index) as db:
        db.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,
            nesting_depth,killed,step_count,status,last_modified_time,not_fully_idle)""")

    def insert(sid, pid=None, title="private title", source="", depth=0, killed=0, count=0, modified=1):
        with sqlite3.connect(index) as db:
            db.execute("INSERT INTO conversation_summaries VALUES(?,?,?,?,?,?,?,'CASCADE_RUN_STATUS_IDLE',?,0)",
                       (sid, pid, title, source, depth, killed, count, modified))

    insert(existing, project, "selected project")
    insert(private, "")
    insert(uid(), "@general")  # Raw host project IDs cannot grant general access.
    for i in range(106):
        insert(uid(), modified=100+i)
    named = dict(id=project, name="selected", can_create=True)
    general = dict(id="@general", name="普通对话", can_create=True)

    def grant(target=None, projects=None, redact=False):
        (root / "scope.json").write_text(json.dumps(dict(general=target, projects=projects, redact=redact)))

    def dispatch(op, **body):
        try:
            return w.dispatch(dict(op=op, body=body))
        except w.LinkFailure as exc:
            assert op == "start" and exc.code in (
                "project_unavailable", "invalid_text", "scope_changed", "start_unconfirmed",
                "session_unverified", "send_unconfirmed")
            return None

    def listing(target="", offset=0):
        return dispatch("list", agent="agy", project=target, offset=offset, include_activity=True)["snapshot"]

    def denied(sid):
        assert not w.authorized(sid)
        for op in ("history", "read", "send", "continue", "stop", "decide"):
            try:
                dispatch(op, session_id=sid)
            except ValueError:
                continue
            raise AssertionError("private chat exposed to " + op)

    # An old or named-only scope never infers @general, including by project name.
    grant(projects=[dict(named, name="@general"), general])
    assert [p["id"] for p in listing()["projects"]] == [project]
    assert dispatch("list", agent="agy", project="@general") is None
    assert dispatch("start", agent="agy", project="@general", text="x") is None
    denied(private)
    grant(dict(general, can_create=False))
    assert not dispatch("capabilities")["create"] and not listing()["projects"][0]["can_create"]
    assert dispatch("start", agent="agy", project="@general", text="x") is None
    grant(general)
    assert dispatch("capabilities")["create"] and listing()["projects"] == [general]
    assert listing()["sessions"] == [] and not listing()["more"]
    denied(private)
    denied(existing)
    for target, text in (("@general", ""), ("@general", " \n\t "), ("@general", None), (project, "x"), ("", "x")):
        assert dispatch("start", agent="agy", project=target, text=text) is None
    with patch.object(w, "SID", existing):
        assert not dispatch("capabilities")["create"]
        assert dispatch("start", agent="agy", project="@general", text="x") is None
        assert dispatch("list", agent="agy", project="@general") is None

    text = "  新建\n\t普通  对话  🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳🌳 "

    def create(sid, target="@general", meta=None, rows=None, accept=True, rotate=False, allocated=None, move=False):
        calls, sends = [], []
        def native(method, payload):
            calls.append(method)
            if method == "ReadProjects":
                assert target == project and payload == {"ids": [project]}
                return {"projects": [named]}
            if method == "GetCascadeModelConfigData":
                return dict(defaultOverrideModelConfig=dict(modelOrAlias=dict(model="different")),
                            clientModelConfigs=[dict(modelOrAlias=dict(model="different"),modelId="another"),
                                                dict(modelOrAlias=dict(model="native"),modelId="gemini-helium-low")],
                            groupedModels={"gemini-helium":dict(supportedThinkingLevels=[dict(thinkingSuffix="low")])})
            if method == "StartCascade":
                expected = dict(source="CORTEX_TRAJECTORY_SOURCE_JETBOX", requestedModel="native")
                if target == project:
                    expected["projectEnvConfig"] = dict(projectId=project, defaultProjectEnvironment={})
                assert payload == expected
                for entry in rows if rows is not None else [dict(title="native title")]:
                    insert(sid, **entry)
                return {"cascadeId": sid, **(allocated or {})}
            assert method == "GetConversationMetadata" and payload == {"conversationId": sid}
            if rotate:
                (root / "owner").write_text(uid())
            return {"metadata": {"rootConversationId": sid} if meta is None else meta}

        def send(who, message, model, base):
            assert (who, message, model, base) == (sid, text, "gemini-helium-low", "new")
            assert w.authorized(who)  # PreToolUse must see the binding before the first send.
            sends.append(who)
            if move:
                with sqlite3.connect(index) as db:
                    db.execute("UPDATE conversation_summaries SET project_id=? WHERE conversation_id=?", (project, who))
            return accept

        with patch.object(w, "native", native), patch.object(w, "send", send):
            reply = dispatch("start", agent="agy", project=target, text=text, model="gemini-helium", effort="low")
        assert calls.count("StartCascade") == 1 and len(sends) <= 1
        return reply, sends

    new = uid()
    result, sent = create(new)
    assert result["created"] == dict(id=new, title=" ".join(text.split())[:22]+"…", project="@general", created=True)
    assert sent == [new] and dispatch("history", session_id=new)["page"]["session_id"] == new
    page = listing()
    assert not page["more"] and len(page["sessions"]) == 1 and "private title" not in json.dumps(page)
    assert page["sessions"][0] == dict(id=new, title="native title", created=True, project="@general", steps=0, activity="idle")
    assert not listing(offset=1)["sessions"]
    grant(general, [named], redact=True)
    other = uid()
    reply, sent = create(other, meta={"projectId": ""}, rows=[dict(pid="")])
    assert sent == [other] and reply["created"]["title"] == "Tapit 新会话"
    assert [p["id"] for p in listing()["projects"]] == ["@general", project]
    assert {s["id"] for s in listing("@general")["sessions"]} == {new, other}
    assert [s["id"] for s in listing(project)["sessions"]] == [existing]
    assert {s["id"] for s in listing()["sessions"]} == {new, other, existing}
    assert "native title" not in json.dumps(listing())
    grant(general, [named])
    regular = uid()
    reply, sent = create(regular, project, {"projectId": project}, [dict(pid=project)])
    assert sent == [regular] and reply["created"]["title"] == " ".join(text.split())[:22]+"…"
    assert {s["id"] for s in listing(project)["sessions"]} == {existing, regular}

    # Wrong identity, project, provenance or incomplete host data must stop before submission.
    for opts in (dict(allocated={"projectId": project}), dict(allocated={"conversationId": uid()}),
                 dict(meta={"rootConversationId":uid()}), dict(meta={"projectId":"","parentConversationId":uid()}),
                 dict(meta={"projectId":"","nestingDepth":1}), dict(meta={"projectId":"","nestingDepth":False}),
                 dict(meta={}), dict(meta={"projectId": project}), dict(meta={"conversationId": uid()}),
                 dict(rows=[]), dict(rows=[{}, {}]), dict(rows=[dict(pid=project)]), dict(rows=[dict(source="cli")]),
                 dict(rows=[dict(depth=1)]), dict(rows=[dict(killed=1)]), dict(rows=[dict(count=1)]), dict(rotate=True)):
        sid = uid()
        assert create(sid, **opts) == (None, []), opts
        assert not w.general_record(sid).exists()
        (root / "owner").write_text(owner)
    for sid in (existing, private, new, "../bad"):
        assert create(sid, rows=[]) == (None, [])
    failed = uid()
    assert create(failed, accept=False) == (None, [failed])
    denied(failed)
    moved = uid()
    assert create(moved, move=True) == (None, [moved])
    denied(moved)
    assert moved not in [s["id"] for s in listing(project)["sessions"]]
    grant(projects=[named])
    denied(new)
    grant(general, [named])
    (root / "owner").write_text(uid())
    denied(new)
    assert not listing("@general")["sessions"]
    (root / "owner").write_text(owner)
    assert w.authorized(new)
    with sqlite3.connect(index) as db:
        db.execute("UPDATE conversation_summaries SET project_id=? WHERE conversation_id=?", (project, new))
    denied(new)
    assert new not in [s["id"] for s in listing()["sessions"]]
    w.general_record(other).write_text(json.dumps(dict(id=private, project="@general", owner=owner)))
    denied(other)
    w.general_record(private).symlink_to(w.general_record(other))
    denied(private)
    assert not listing("@general")["sessions"]
    print("PASS isolated general targets, mixed projects, exact new IDs, creation failures, ownership and private history")

    # AGY Desktop uses outside-of-project for its native general bucket.
    # Only the explicit --general scope includes these older Desktop roots.
    out = "outside-of-project"
    old = uid()
    insert(old, out, title="desktop original")
    others = []
    for props in (dict(source="cli"),dict(depth=1),dict(killed=1)):
        bad = uid()
        insert(bad, out, **props)
        others.append(bad)
    grant(projects=[named])
    denied(old)
    assert old not in {s["id"] for s in listing()["sessions"]}
    grant(general, [named], redact=True)
    assert w.authorized(old)
    row, = listing("@general")["sessions"]
    assert row["id"] == old and row["project"] == "@general" and not row["created"]
    assert "desktop original" not in json.dumps(row)
    for bad in others:
        denied(bad)
    native_general = uid()
    result, sent = create(native_general, meta={"projectId":out}, rows=[dict(pid=out)],
                          allocated={"projectId":out})
    assert result["created"]["project"] == "@general" and sent == [native_general]
    with sqlite3.connect(index) as db:
        db.execute("ALTER TABLE conversation_summaries ADD COLUMN parent_conversation_id TEXT DEFAULT ''")
        db.execute("UPDATE conversation_summaries SET parent_conversation_id=? WHERE conversation_id=?", (old,native_general))
    denied(native_general)
    assert [s["id"] for s in listing("@general")["sessions"]] == [old]
    with patch.object(w,"SID",old):
        assert listing()["sessions"][0]["project"] == ""
        assert not w.authorized(existing)
    print("PASS native general roots, explicit opt-in, CLI/child isolation, creation and redaction")

    # Desktop can store project_id='' or NULL with no workspace. Existing
    # rows in this fixture have no such evidence, so give them a workspace.
    blanks = [uid(), uid(), uid()]
    with sqlite3.connect(index) as db:
        db.execute("""ALTER TABLE conversation_summaries ADD COLUMN workspace_uris
                      TEXT DEFAULT '["file:///other"]'""")
        def native_row(sid, pid="", ws="", parent="", source="", depth=0, killed=0, modified=800):
            db.execute("""INSERT INTO conversation_summaries VALUES
                (?,?, 'Desktop',?,?,?,0,'CASCADE_RUN_STATUS_IDLE',?,0,?,?)""",
                (sid,pid,source,depth,killed,modified,parent,ws))
        native_row(blanks[0])
        native_row(blanks[1], None, "[]")
        native_row(blanks[2], "", None)
        rejected = []
        for values in (dict(parent=old), dict(depth=1), dict(source="cli"),
                       dict(killed=1), dict(ws='["file:///other"]'), dict(pid="@general")):
            rejected.append(uid())
            native_row(rejected[-1], **values)
        for i in range(103):
            native_row("invalid-"+str(i),modified=900)
    assert {s["id"] for s in listing("@general")["sessions"]} == {old,*blanks}
    for sid in blanks:
        assert w.authorized(sid)
        assert dispatch("history",session_id=sid)["page"]["session_id"] == sid
    for sid in rejected: denied(sid)
    grant(projects=[named])
    for sid in blanks: denied(sid)
    grant(general, [named], redact=True)
    many = [uid() for _ in range(112)]
    with sqlite3.connect(index) as db:
        for sid in many: native_row(sid)
    first = listing("@general")
    last = listing("@general",len(first["sessions"]))
    assert first["more"] and not last["more"]
    combined = first["sessions"] + last["sessions"]
    assert len(combined)==116 and {s["id"] for s in combined} == {old,*blanks,*many}
    assert all(s["project"]=="@general" and not s["created"] and s["title"]!="Desktop" for s in combined)
    with sqlite3.connect(index) as db:
        db.execute("UPDATE conversation_summaries SET workspace_uris=? WHERE conversation_id=?",
                   ('["file:///other"]',blanks[0]))
    denied(blanks[0])
    print("PASS unassigned Desktop roots, history, pagination, isolation and reclassification")
