"""Synthetic AGY Desktop index, step wire records and artifacts. No live Link."""
import json
from pathlib import Path
import sqlite3
import sys
import tempfile
import uuid
from unittest.mock import patch


def uid():
    return str(uuid.uuid4())


def varint(value):
    if value < 128:
        return bytes([value])
    return bytes([128 | (value & 127)]) + varint(value >> 7)


def pb(n, value):
    if type(value) is int:
        return varint(n << 3) + varint(value)
    value = value.encode() if isinstance(value, str) else value
    return varint(n << 3 | 2) + varint(len(value)) + value


def unexpected(*args, **kwargs):
    raise AssertionError("the panel must not contact or resume a cascade")


plugin = Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as tmp:
    home = Path(tmp).resolve()
    root = home/"link"
    root.mkdir(mode=0o700)
    code = (plugin/"worker.py").read_text()
    for key, value in dict(SESSION="projects", ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@" + key + "@@", repr(value))
    (root/"worker.py").write_text(code)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w
    import session_panel as module

    w.SOURCE = home/"antigravity"
    w.send = w.current = w.native = unexpected
    (root/"enabled").write_text("projects")
    (root/"owner").write_text(uid())
    project, private_project = uid(), uid()
    scope = dict(projects=[dict(id=project), dict(id=private_project)], general=dict(id="@general"))

    def grant(**changes):
        (root/"scope.json").write_text(json.dumps(dict(scope, **changes)))

    grant()
    assert w.dispatch(dict(op="capabilities"))["read_panel"]
    sid, side, independent, agent, branch, origin = (uid() for _ in range(6))
    directory = w.SOURCE/"brain"/sid
    directory.mkdir(parents=True)
    (w.SOURCE/"conversations").mkdir()
    uri = "file:///PRIVATE/project"
    w.project_directory().mkdir(parents=True)
    (w.project_directory()/(project+".json")).write_text(json.dumps(dict(
        id=project, projectResources=dict(resources=[dict(gitFolder=dict(folderUri=uri))]))))

    db = sqlite3.connect(w.SOURCE/"conversation_summaries.db", isolation_level=None)
    db.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,
               nesting_depth,killed,step_count,status,not_fully_idle,raw_summary,
               workspace_uris,parent_conversation_id)""")

    def add(target, title="PRIVATE", pid=project, parent="", typ=4, src=18, source="", killed=0,
            body=b"", extra_meta=b"", count=0, status="IDLE", root_id=None, workspace="[]"):
        meta = pb(6, root_id or parent or target) + pb(18, pid) + extra_meta
        if parent:
            meta += pb(5, parent) + pb(17, 1)
        raw = pb(4, uid()) + pb(17, meta) + pb(20, src) + pb(22, typ) + body
        db.execute("INSERT INTO conversation_summaries VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
                   (target, pid, title, source, int(bool(parent)), killed, count,
                    "CASCADE_RUN_STATUS_"+status, 0, raw, workspace, parent))

    annotations = pb(17, side) + pb(17, independent) + pb(18, pb(1, side) + pb(2, "Branch question"))
    workspace = pb(9, pb(1, uri) + pb(4, "topic"))
    add(sid, "Main", body=pb(15, annotations) + pb(24, origin) + pb(29, 1) + workspace, count=8,
        workspace=json.dumps([uri]))
    add(side, parent=sid, typ=22)
    add(independent, "Independent question", typ=22)
    add(agent, "Agent", parent=sid, src=16, source="subagent", status="RUNNING")
    add(branch, "Fork", body=pb(24, sid))
    add(origin, "Source")
    add(uid(), parent=sid)  # No proof that a nested target is a chat or subagent.
    add(uid(), parent=sid, typ=22)  # Missing the parent annotation.
    add(uid(), parent=sid, src=16, root_id=uid())
    add(uid(), parent=sid, src=16, pid=private_project)
    add(uid(), parent=sid, src=16, killed=1)
    add(uid(), parent=sid, src=16, extra_meta=pb(19, uid()))
    add(uid(), parent=sid, src=16, body=pb(15, pb(4, 1)))
    add(uid(), parent=agent, src=16)
    add(uid(), source="cli", body=pb(24, sid))
    add(uid(), pid=private_project, body=pb(24, sid))
    add(uid(), body=pb(24, sid)+pb(27, 1))
    duplicate = uid()
    add(duplicate, body=pb(24, sid))
    add(duplicate, pid=private_project)

    trace = sqlite3.connect(w.SOURCE/"conversations"/(sid+".db"), isolation_level=None)
    trace.execute("CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_type,status,step_payload)")
    pr = "https://github.com/team/app/pull/42"
    url = "https://docs.example.org/guide"
    trace.executemany("INSERT INTO steps VALUES(?,?,?,?)", [
        (0,14,3,pb(19,pb(1,"PRIVATE"))),
        (1,15,3,pb(20,pb(1,"[PR]("+pr+") "+pr+" https://public.org/?token=PRIVATE https://name:PRIVATE@example.com")
                   +pb(3,"https://PRIVATE.invalid/")+pb(7,pb(3,"https://PRIVATE.invalid/")))),
        (2,21,3,pb(28,pb(23,"PRIVATE"))),
        (3,132,2,pb(148,pb(1,"PRIVATE task id")+pb(7,"Build")+pb(2,"PRIVATE log"))+pb(140,b"")),
        (4,31,3,pb(40,pb(1,url))),
        (5,33,3,pb(42,pb(2,pb(3,url)+pb(4,"PRIVATE")))),
        (6,8,3,pb(14,pb(17,1)+pb(18,pb(1,"release"))+pb(4,"PRIVATE"))),
        (7,15,3,pb(20,pb(1,"https://github.com/team/app/issues/42")))])
    trace.execute("ALTER TABLE steps ADD COLUMN task_details")
    trace.execute("ALTER TABLE steps ADD COLUMN metadata")
    trace.execute("UPDATE steps SET task_details=? WHERE idx=2", (pb(1,"PRIVATE job id")+pb(7,"Done"),))
    for name, extra in (("Plan.md", {}), ("PRIVATE.md", dict(userFacing=False)),
                        ("PRIVATE2.md", dict(cascadeId=uid())), (".env", {})):
        (directory/name).write_text("PRIVATE body")
        (directory/(name+".metadata.json")).write_text(json.dumps(dict(
            dict(userFacing=True, summary="PRIVATE", artifactType="ARTIFACT_TYPE_IMPLEMENTATION_PLAN"), **extra)))
    (directory/"PRIVATE3.md").symlink_to(directory/"Plan.md")
    (directory/"PRIVATE3.md.metadata.json").write_text('{"userFacing":true}')
    (directory/"PRIVATE4.md").write_text("PRIVATE")
    (directory/"PRIVATE4.md.metadata.json").write_text('{"userFacing":true}'.ljust(65536)+'{"userFacing":false}')
    (directory/"PRIVATE5.md").write_text("PRIVATE")
    (directory/"PRIVATE5.md.metadata.json").symlink_to(directory/"Plan.md.metadata.json")

    def read(**overrides):
        return w.dispatch(dict(op="session.panel.read", body=dict(dict(session_id=sid, project=project), **overrides)))

    def denied(**overrides):
        try:
            assert read(**overrides) is None
        except ValueError:
            pass

    panel = read()["panel"]
    assert not panel["incomplete"], panel
    assert panel["session_id"] == sid and panel["project"] == project
    items = panel["items"]
    assert "PRIVATE" not in json.dumps(panel) and agent not in json.dumps(panel) and side not in json.dumps(panel)
    assert sorted(x["kind"] for x in items) == sorted(["side","side","agent","fork","parent","artifact",
                                                      "environment","branch","source","source","pr","skill","task","task"])
    by_title = {x["title"]:x for x in items}
    assert by_title["Agent"]["status"] == "running" and by_title["Build"]["status"] == "running"
    assert by_title["Done"]["status"] == "completed"
    assert by_title["team/app #42"]["url"] == pr and by_title["team/app #42"]["status"] == "mentioned"
    assert by_title["topic"]["branch"] == "topic"
    assert by_title["Branch question"]["kind"] == "side"
    assert {x["session_id"] for x in items if x.get("can_open")} == {independent, branch, origin}
    assert {x["session_id"] for x in items if x.get("can_send")} == {branch, origin}
    assert all(x["project"] == project for x in items if x.get("can_open"))
    assert all("session_id" not in x and "project" not in x for x in items if not x.get("can_open"))
    assert read()["panel"] == panel
    for name in ("Plan.md", "PRIVATE.md", "PRIVATE2.md", "PRIVATE3.md", "PRIVATE4.md", "PRIVATE5.md"):
        allowed = w.dispatch(dict(op="artifact.check", body=dict(session_id=sid, path=str(directory/name))))
        assert bool(allowed) == (name == "Plan.md")
    malformed = directory/"Plan.md.metadata.json"
    contents = malformed.read_text()
    malformed.write_text('{"userFacing":false,"userFacing":true}')
    partial = read()["panel"]
    assert partial["incomplete"] and not any(x["kind"] == "artifact" for x in partial["items"])
    malformed.write_text(contents)
    assert read(session_id=branch)["panel"]["items"][0]["session_id"] == sid
    parent, = read(session_id=independent)["panel"]["items"]
    assert parent["kind"] == "parent" and parent["session_id"] == sid
    for target in (side, agent, duplicate, uid()):
        denied(session_id=target)
    denied(project=private_project)
    denied(project="@general")
    denied(path="/private")
    original, = db.execute("SELECT raw_summary FROM conversation_summaries WHERE conversation_id=?", (sid,)).fetchone()
    for bad in (original+pb(27,1), original+pb(17,b""), bytes(1048577)):
        db.execute("UPDATE conversation_summaries SET raw_summary=? WHERE conversation_id=?", (bad,sid))
        denied()
    db.execute("UPDATE conversation_summaries SET raw_summary=? WHERE conversation_id=?", (original,sid))
    grant(redact=True)
    redacted = read()["panel"]["items"]
    assert not {"Agent","Fork","Source","Independent question","Branch question","Plan.md","topic","Build"}.intersection(
        x["title"] for x in redacted)
    assert all("url" not in x for x in redacted)
    grant()
    with patch.object(w,"SID",sid):
        assert not any(x["kind"] in ("side","parent","fork","agent","branch","environment")
                       for x in read()["panel"]["items"])
        denied(session_id=branch)
    general = uid()
    add(general, pid="outside-of-project")
    assert read(session_id=general, project="@general")["panel"]["items"] == []
    denied(session_id=general)
    with patch.object(module, "_artifacts", side_effect=lambda *_:grant(projects=[])):
        denied()
    grant()
    # A target can move to another *also granted* project during the read.
    # An independently valid ID must not leak its old relationship or title.
    for changed in (agent, branch):
        with patch.object(module, "_artifacts", side_effect=lambda *_:db.execute(
                "UPDATE conversation_summaries SET project_id=? WHERE conversation_id=?", (private_project, changed))):
            denied()
        db.execute("UPDATE conversation_summaries SET project_id=? WHERE conversation_id=?", (project, changed))
    with patch.object(module, "_steps", side_effect=lambda *_:db.execute(
            "UPDATE conversation_summaries SET project_id=? WHERE conversation_id=?", (private_project, sid))):
        denied()
    db.execute("UPDATE conversation_summaries SET project_id=? WHERE conversation_id=?", (project, sid))
    trace.execute("DELETE FROM steps WHERE idx=7")
    partial = read()["panel"]
    assert partial["incomplete"] and not any(x.get("url") for x in partial["items"])
    total, = (x for x in partial["items"] if x["kind"] == "task")
    assert "共 1 项" in total["title"] and "status" not in total
    for _ in range(260):
        add(uid(), "Job", parent=sid, src=16)
    partial = read()["panel"]
    assert partial["incomplete"] and len(partial["items"]) <= 256
    assert len(json.dumps(partial,ensure_ascii=False).encode()) < 256 << 10
    add(sid, pid=private_project)
    denied()
    print("PASS scoped AGY panel, relationships, background tasks, links, artifacts, redaction and revocation")
