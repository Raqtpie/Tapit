"""Offline exercises with a fake project index and fake role-separated transcripts."""
from pathlib import Path
import json
import sqlite3
import sys
import tempfile
import uuid
from unittest.mock import patch

plugin=Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as tmp:
    root=Path(tmp).resolve()
    code=(plugin/"worker.py").read_text()
    for k,v in dict(SESSION="projects",ROOT=str(root),WRITE_ROOT="",NATIVE_STOP=False).items():
        code=code.replace("@@"+k+"@@",repr(v))
    (root/"worker.py").write_text(code)
    sys.path[:0]=[str(root),str(plugin)]
    import worker as w
    from catalog import sent_at_ms
    w.native=lambda method,params: {}
    w.SOURCE=root
    (root/"enabled").write_text("projects")
    (root/"owner").write_text(str(uuid.uuid4()))
    a,b,c,x,y,z=[str(uuid.uuid4())for _ in range(6)]
    cfg=dict(redact=True,projects=[dict(id=a,name="one",can_create=True),dict(id=b,name="two",can_create=False)])
    (root/"scope.json").write_text(json.dumps(cfg))
    with sqlite3.connect(root/"conversation_summaries.db")as db:
        db.execute("CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,nesting_depth,killed,step_count,status,last_modified_time,not_fully_idle)")
        for i,(sid,p,source,depth,killed) in enumerate(((x,a,"",0,0),(y,b,"",0,0),(z,c,"",0,0),
                (str(uuid.uuid4()),a,"cli",0,0),(str(uuid.uuid4()),a,"",1,0),(str(uuid.uuid4()),a,"",0,1))):
            db.execute("INSERT INTO conversation_summaries VALUES(?,?,?,?,?,?,5,'idle',?,0)",(sid,p,"PRIVATE",source,depth,killed,i))
    def dispatch(op, **body):
        try:
            return w.dispatch(dict(op=op,body=body))
        except w.LinkFailure as exc:
            assert op == "start" and exc.code in ("project_unavailable", "session_unverified")
            return None
    s=dispatch("list",agent="agy")["snapshot"]
    assert len(s["sessions"])==2 and "PRIVATE"not in json.dumps(s)
    assert all("activity" not in info for info in s["sessions"])
    with sqlite3.connect(root/"conversation_summaries.db") as db:
        db.execute("UPDATE conversation_summaries SET status='CASCADE_RUN_STATUS_IDLE' WHERE conversation_id=?",(x,))
        db.execute("UPDATE conversation_summaries SET not_fully_idle=1,status='CASCADE_RUN_STATUS_RUNNING' WHERE conversation_id=?",(y,))
    def activities():
        result=dispatch("list",agent="agy",include_activity=True)["snapshot"]
        assert "PRIVATE" not in json.dumps(result)
        return {r["id"]:r["activity"] for r in result["sessions"]}
    assert activities()=={x:"idle",y:"running"}
    for who in [z,y]:
        with patch.object(w,"waiting_for_input",side_effect=lambda sid:sid==who):
            assert activities()=={x:"idle",y:"pending" if who==y else "running"}
    assert activities()=={x:"idle",y:"running"}

    assert dispatch("list",agent="agy",project=b)["snapshot"]["sessions"][0]["id"]==y
    assert dispatch("list",agent="agy",project=c) is None
    assert not w.authorized(z) and not w.authorized("../bad")
    with patch.object(w,"native",side_effect=AssertionError("native call not allowed")):
        for project in (b,c):
            assert dispatch("start",agent="agy",project=project,text="demo")is None
    for op in ("history","send","stop","decide"):
        try:dispatch(op,session_id=z)
        except ValueError:pass
        else:raise AssertionError("out-of-scope conversation")
    path=root/"brain"/x/".system_generated/logs"
    path.mkdir(parents=True)
    records=[
        ("USER_INPUT","<USER_REQUEST>first</USER_REQUEST><ADDITIONAL_METADATA>PRIVATE</ADDITIONAL_METADATA>"),
        ("PLANNER_RESPONSE","hello"),("GENERIC","PRIVATE"),("USER_INPUT","<USER_REQUEST>again</USER_REQUEST>"),
        ("PLANNER_RESPONSE","hello again")]
    times=["2025-01-01T08:00:00.123456789+08:00",1735689601.234,1735689602,1735689603123,None]
    with (path/"transcript.jsonl").open("w")as out:
        for i,(kind,text)in enumerate(records):
            record=dict(step_index=i,type=kind,content=text,model="gemini-4-neon-high",thinking="PRIVATE",
                        updated_at=1735689620,metadata={"created_at":1735689621},duration_ms=2222)
            if times[i] is not None:
                record["created_at"]=times[i]
            print(json.dumps(record),file=out)
    page=dispatch("history",session_id=x,limit=2)["page"]
    earlier=dispatch("history",session_id=x,limit=2,before=page["entries"][0]["step"])["page"]
    assert page["more"] and not earlier["more"]
    items=earlier["entries"]+page["entries"]
    assert [i["step"]for i in items]==[0,1,3,4] and "PRIVATE"not in json.dumps(items)
    assert items[-1]["model"]=="gemini-4-neon" and items[-1]["effort"]=="high"
    assert [i.get("sent_at_ms") for i in items]==[1735689600123,1735689601234,1735689603123,None]
    assert "sent_at_ms" not in items[-1] and all("duration_ms" not in i for i in items)
    assert dispatch("history",session_id=x,limit=2)["page"]==page
    # A lock before the first journal write need not invalidate an
    # unchanged, authorized page. Live scope still wins over every cache.
    lock=sqlite3.connect(root/"conversation_summaries.db")
    try:
        lock.execute("BEGIN EXCLUSIVE")
        with patch.object(w,"db",side_effect=AssertionError("reopened unchanged locked index")):
            assert dispatch("history",session_id=x,limit=2)["page"]==page
    finally:
        lock.rollback()
        lock.close()
    real_history=w.history
    def move_during_read(*args):
        result=real_history(*args)
        with sqlite3.connect(root/"conversation_summaries.db") as conn:
            conn.execute("UPDATE conversation_summaries SET project_id=? WHERE conversation_id=?",(c,x))
        return result
    with patch.object(w,"history",move_during_read):
        try:
            dispatch("history",session_id=x,limit=2)
        except ValueError:
            pass
        else:
            raise AssertionError("history outlived a project change")
    with sqlite3.connect(root/"conversation_summaries.db") as conn:
        conn.execute("UPDATE conversation_summaries SET project_id=? WHERE conversation_id=?",(a,x))
    assert dispatch("history",session_id=x,limit=2)["page"]==page
    for raw,expected in [
            (1.5e9,1500000000000),(1.5e12,1500000000000),
            (946684800,946684800000),(4102444799999,4102444799999),
            ("1999-12-31T19:00:00-0500",946684800000),
            ("2000-01-01T00:00:00.1Z",946684800100),
            ("2099-12-31T23:59:59.999999Z",4102444799999)]:
        assert sent_at_ms(raw)==expected, raw
    for invalid in (None, False, {}, [], float("nan"), float("inf"), -1, 946684799.999,
                    946684799999, 4102444800, 4102444800000, 1735689600000000,
                    "2000-01-01T00:00:00+00:01","2100-01-01T00:00:00Z",
                    "2025-01-01T00:00:00","2025-02-29T01:02:03Z","2025-03-01T00:00:00+01:60",
                    "2025-01-01T00:00:00Z PRIVATE"):
        assert sent_at_ms(invalid) is None, invalid
    def fake(method,payload):
        return {"ReadProjects":{"projects":[{"id":a,"name":"one"}]},
                "GetCascadeModelConfigData":{"defaultOverrideModelConfig":{"modelOrAlias":{"model":"TEST"}},
                    "clientModelConfigs":[{"modelOrAlias":{"model":"TEST"},"modelId":"test-low"}]},
                "StartCascade":{"cascadeId":str(uuid.uuid4())},
                "GetConversationMetadata":{"metadata":{"projectId":c}}}[method]
    with patch.object(w,"native",side_effect=fake),patch.object(w,"send",side_effect=AssertionError("wrong project")):
        assert dispatch("start",agent="agy",project=a,text="demo")is None
    print("PASS project scoping, masking, paging, metadata stripping, model variants and creation mismatch")

    # A project can precede both the first conversation and its SQLite index.
    # Keep the same worker and registration throughout creation and deletion.
    with tempfile.TemporaryDirectory() as catalog:
        base = Path(catalog).resolve()
        directory = base/"projects"
        directory.mkdir()
        first, second = str(uuid.uuid4()), str(uuid.uuid4())
        def add(pid, **props):
            (directory/(pid+".json")).write_text(json.dumps(dict(
                id=pid, name="empty", projectResources={"resources": []}, **props)))
        with patch.object(w, "project_directory", return_value=directory), patch.object(w, "SOURCE", base):
            (root/"scope.json").write_text(json.dumps(dict(discover_projects=True,discover_create=True)))
            empty = dispatch("list", agent="agy")["snapshot"]
            assert empty["projects"] == [] and empty["sessions"] == [] and not empty["more"]
            caps = dispatch("capabilities")
            assert caps["create"] and caps["read_worktree"] and caps["project_count"] == 0
            assert dispatch("list", agent="agy", project=first) is None
            add(first, environments={"environments":[]})
            index = base/"conversation_summaries.db"
            def snapshot():
                page = dispatch("list", agent="agy", include_start_default=True)["snapshot"]
                assert page["sessions"] == [] and not page["more"]
                assert "projectResources" not in json.dumps(page) and "environments" not in json.dumps(page)
                return {p["id"]:p.get("can_create", False) for p in page["projects"]}
            assert snapshot() == {first:False} and not index.exists()
            with sqlite3.connect(index) as db:
                assert snapshot() == {first:False}
                db.execute("CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,nesting_depth,killed,step_count,status,last_modified_time,not_fully_idle)")
            assert snapshot() == {first:True}
            add(second)
            assert snapshot() == {first:True, second:True}
            add(first, archived=True)
            assert snapshot() == {second:True}
            (directory/(second+".json")).unlink()
            assert snapshot() == {}
            # General and fixed grants don't implicitly become discovery grants.
            add(second)
            (root/"scope.json").write_text(json.dumps(dict(projects=[dict(id=first,name="explicit",can_create=False)],
                                                         general=dict(id="@general",can_create=True))))
            assert snapshot() == {first:False,"@general":True}
            assert dispatch("list",agent="agy",project=second) is None
            assert not dispatch("capabilities")["read_worktree"]
            assert dispatch("start",agent="agy",project=second,text="test") is None
            # Match an existing three-project plus general installation.
            # An explicit update to the fixed list is visible to this same
            # worker but never changes the grant to automatic discovery.
            fixed = [dict(id=pid, name="same name", can_create=True) for pid in (a, b, c)]
            def write_fixed():
                cfg = dict(projects=fixed, general=dict(id="@general", can_create=True))
                (root/"scope.json").write_text(json.dumps(cfg))
            write_fixed()
            original = {a:True, b:True, c:True, "@general":True}
            assert snapshot() == original
            assert dispatch("list",agent="agy",project=second) is None
            fixed.append(dict(id=second, name="empty", can_create=False))
            write_fixed()
            add(first)
            assert snapshot() == {**original, second:False}
            assert dispatch("capabilities")["project_count"] == 4
            assert dispatch("list",agent="agy",project=first) is None
            assert dispatch("start",agent="agy",project=second,text="test") is None
            (root/"scope.json").write_text(json.dumps({}))
            assert dispatch("list", agent="agy") is None
            # A broken or redirected existing index is never an empty catalog.
            (root/"scope.json").write_text(json.dumps(dict(discover_projects=True)))
            index.unlink()
            index.symlink_to(root/"conversation_summaries.db")
            try:
                dispatch("list", agent="agy")
            except ValueError:
                pass
            else:
                raise AssertionError("accepted symlinked conversation index")
    print("PASS empty and newly created Desktop projects, absent or initializing index, stable explicit grants")

    # Only a new unfiltered registration follows new Desktop projects.
    with tempfile.TemporaryDirectory() as catalog:
        directory = Path(catalog).resolve()/"projects"
        directory.mkdir()
        def put(pid, name, **metadata):
            (directory/(pid+".json")).write_text(json.dumps(dict(id=pid,name=name,**metadata)))
        put(a,"same",sidecar=None)
        put(b,"same")
        put(c,"archived",archived=True)
        put(str(uuid.uuid4()),"system",sidecar={})
        more = [str(uuid.uuid4()) for _ in range(51)]
        for pid in more: put(pid,"empty")
        with patch.object(w,"project_directory",return_value=directory):
            (root/"scope.json").write_text(json.dumps(dict(discover_projects=True,discover_create=False)))
            page=dispatch("list",agent="agy")["snapshot"]
            assert len(page["projects"])==53 and all(not p["can_create"] for p in page["projects"])
            assert dispatch("capabilities")["project_count"]==53
            assert {s["id"] for s in page["sessions"]}=={x,y} and not w.authorized(z)
            put(c,"newly opened")
            put(b,"archived",archived=True)
            (root/"scope.json").write_text(json.dumps(dict(discover_projects=True,discover_create=True)))
            page=dispatch("list",agent="agy")["snapshot"]
            assert {s["id"] for s in page["sessions"]}=={x,z} and w.authorized(z) and not w.authorized(y)
            assert all(p["can_create"] for p in page["projects"])
            (root/"scope.json").write_text(json.dumps(dict(projects=cfg["projects"][:1])))
            assert not w.authorized(z) and len(dispatch("list",agent="agy")["snapshot"]["projects"])==1
    print("PASS live project discovery, independent create grant, empty projects, duplicate names, and explicit scope")
