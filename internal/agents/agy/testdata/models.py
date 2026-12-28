"""Only synthetic model metadata and an isolated argv recorder, never a real agent."""
import json
import os
from pathlib import Path
import sqlite3
import sys
import tempfile
import uuid
from unittest.mock import patch


def uid():
    return str(uuid.uuid4())


def option(name, enum, **extra):
    return dict(modelId=name, modelOrAlias=dict(model=enum), **extra)


plugin = Path(__file__).resolve().parents[1]/"plugin"
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp).resolve()
    code = (plugin/"worker.py").read_text()
    for key, value in dict(SESSION="projects", ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@"+key+"@@", repr(value))
    (root/"worker.py").write_text(code)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w
    w.SOURCE = root
    sid, project = uid(), uid()
    (root/"owner").write_text(uid())
    target = dict(id=project, name="fixture", can_create=True)
    (root/"scope.json").write_text(json.dumps(dict(projects=[target])))
    (root/"enabled").write_text("projects")
    index = root/"conversation_summaries.db"
    with sqlite3.connect(index) as db:
        db.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,title,source,
            nesting_depth,killed,step_count,status,last_modified_time,not_fully_idle)""")
        db.execute("INSERT INTO conversation_summaries VALUES(?,?,'Example','',0,0,3,'CASCADE_RUN_STATUS_IDLE',1,0)",
                   (sid, project))

    grouped = dict(displayName="Model A", defaultThinkingSuffix="-low",
                   supportedThinkingLevels=[dict(thinkingSuffix=s) for s in ("low","high","-max","missing")])
    plans = [option("model-a-low","MODEL_LOW",quotaInfo={"resetTime":"PRIVATE"}),
             option("model-a-high","MODEL_HIGH",disabled=True), option("model-a-max","MODEL_MAX"),
             option("model-a-extra","MODEL_HIDDEN"), option("solo","SOLO",label="Independent"),
             option("dup","DUP"), option("dup","OTHER"), option("bad","INVALID",disabled=0),
             option("pro","TIER"), option("-flag","FLAG"), option("path/foo","PATH"),
             dict(modelId="alias", modelOrAlias=dict(alias="PRIVATE"))]
    cfg = dict(clientModelConfigs=plans, groupedModels={"model-a":grouped},
               defaultOverrideModelConfig=dict(modelOrAlias=dict(model="SOLO")))
    starts, reads = [], []
    def host(method, params):
        if method == "GetCascadeModelConfigData":
            assert params == {}
            reads.append(method)
            return cfg
        if method == "ReadProjects":
            assert params == {"ids":[project]}
            return {"projects":[target]}
        if method == "StartCascade":
            starts.append(params["requestedModel"])
            created = uid()
            with sqlite3.connect(index) as db:
                db.execute("INSERT INTO conversation_summaries VALUES(?,?,'New','',0,0,0,'CASCADE_RUN_STATUS_IDLE',1,0)",
                           (created, project))
            return {"cascadeId":created}
        assert method == "GetConversationMetadata"
        return dict(metadata=dict(projectId=project,rootConversationId=params["conversationId"]),numSteps=0)

    w.native = host
    w.current = lambda sid: ("3", "completed", 4, "done")
    def rpc(op, **body):
        return w.dispatch(dict(op=op,body=body))

    def rejected(op, **body):
        try:
            rpc(op, **body)
        except ValueError:
            return
        raise AssertionError("unsupported choice")

    def models():
        return rpc("list", agent="agy")["snapshot"]["models"]

    assert models() == [dict(id="model-a", name="Model A", efforts=["low","max"]),
                        dict(id="solo", name="Independent", efforts=[])]
    # The desktop catalog has no conversation ID. Its default cannot stand
    # in for an unsent composer choice or for the model that actually replied.
    assert "model" not in rpc("list", agent="agy")["snapshot"]["sessions"][0]
    brain = root/"brain"/sid
    brain.mkdir(parents=True)
    (brain/"transcript.jsonl").write_text(json.dumps(
        dict(step_index=1,type="PLANNER_RESPONSE",content="answer",model="other-high")))
    response = rpc("history", session_id=sid)["page"]["entries"][0]
    assert (response["model"],response["effort"]) == ("other","high")
    with patch.object(w, "native", side_effect=TimeoutError()):
        snapshot = rpc("list", agent="agy")["snapshot"]
        assert not snapshot["models"] and snapshot["sessions"][0]["id"] == sid
    with patch.dict(cfg, errorMessage="PRIVATE"):
        assert models() == []
    with patch.dict(cfg, groupedModels={}):
        assert all(not m["efforts"] for m in models())
        assert "model-a-max" in {m["id"] for m in models()}
    assert w.select_model(dict(model="model-a")) == ("model-a-low","MODEL_LOW")
    assert w.select_model(dict(model="model-a-max")) == ("model-a-max","MODEL_MAX")

    # Keep input settings, the generated response and the next blank draft
    # different. These fixtures contain no real prompts or private metadata.
    assert rpc("capabilities")["read_models"] is True
    (root/"conversations").mkdir()
    chat = root/"conversations"/(sid+".db")
    def input_step(number):
        value = bytes((8, number & 127 | 128, number >> 7))
        return b"\x9a\x01\x07\x62\x05\x0a\x03" + value
    with sqlite3.connect(chat) as db:
        db.execute("CREATE TABLE steps(idx INTEGER PRIMARY KEY, step_type INTEGER, step_payload BLOB)")
        db.executemany("INSERT INTO steps VALUES (?,?,?)", [
            (0,14,input_step(1535)), (1,14,input_step(1534)), (2,15,input_step(1535)),
        ])
    def update_input(payload):
        with sqlite3.connect(chat) as db:
            db.execute("UPDATE steps SET step_payload=? WHERE idx=1", (payload,))
    def read():
        return rpc("model.read", session_id=sid)
    def defaults():
        return rpc("list", agent="agy", include_start_default=True)["snapshot"].get("start_default")
    def selection(model, effort):
        return {"selection":dict(session_id=sid, model=model, effort=effort, revision="", writable=False)}
    state = root/"antigravity_state.pbtxt"
    state.write_text("last_selected_agent_model:  MODEL_PLACEHOLDER_M535\n")
    state.chmod(0o644)  # AGY-managed, unlike Tapit's 0600 state.
    cfg34 = dict(clientModelConfigs=[option("neon-low","MODEL_PLACEHOLDER_M534"),
                                    option("neon-xhigh","MODEL_PLACEHOLDER_M535"),
                                    option("helium-medium","MODEL_PLACEHOLDER_M557"),
                                    option("named","MODEL_NAMED")],
                 groupedModels={
                     "neon":dict(displayName="Gemini Neon",supportedThinkingLevels=[
                         dict(thinkingSuffix="-low"),dict(thinkingSuffix="-xhigh")]),
                     "helium":dict(supportedThinkingLevels=[dict(thinkingSuffix="-medium")])})
    with patch.dict(cfg, cfg34):
        assert "start_default" not in rpc("list",agent="agy")["snapshot"]
        assert defaults() == dict(model="neon",effort="xhigh")
        assert w.select_model({}) == ("neon-xhigh","MODEL_PLACEHOLDER_M535")
        assert read() == selection("neon","low")
        assert rpc("history", session_id=sid)["page"]["entries"][0]["model"] == "other"
        state.write_text("last_selected_agent_model: MODEL_PLACEHOLDER_M557\n")
        assert defaults() == dict(model="helium",effort="medium")
        assert read() == selection("neon","low")
        with sqlite3.connect(index) as db:
            db.execute("UPDATE conversation_summaries SET step_count=0 WHERE conversation_id=?", (sid,))
        assert read() == selection("helium","medium")
        with sqlite3.connect(index) as db:
            db.execute("UPDATE conversation_summaries SET step_count=3 WHERE conversation_id=?", (sid,))
        with patch.object(w, "metadata", return_value=(project,"CASCADE_RUN_STATUS_IDLE",4,0)):
            assert read() is None
        with patch.object(w, "authorized", return_value=True), patch.object(w, "metadata", side_effect=[
                (project,"CASCADE_RUN_STATUS_IDLE",3,0), (project,"CASCADE_RUN_STATUS_RUNNING",4,1)]):
            assert read() is None
        with patch.dict(cfg34["clientModelConfigs"][0], disabled=True):
            assert read() is None
        with patch.dict(cfg,clientModelConfigs=cfg34["clientModelConfigs"] + [
                option("other","MODEL_PLACEHOLDER_M534")]):
            assert read() is None
        for payload in (None,b"",input_step(1999),b"x"* (w.MAX_SIZE+1)):
            update_input(payload)
            assert read() is None  # never fall back to earlier turns, response or global
        update_input(input_step(1534)*2)
        rejected("model.read",session_id=sid)
        update_input(input_step(1534)[:-1])
        rejected("model.read",session_id=sid)
        update_input(input_step(1534))
        with patch.object(w,"native",side_effect=AssertionError("out of scope")):
            rejected("model.read",session_id=uid())
        with patch.object(w,"native",side_effect=TimeoutError()):
            assert read() is None
        with patch.object(w,"authorized",side_effect=[True,True,False]):
            assert read() is None
        # Non-placeholder enum names can be resolved only by asking the host
        # for the exact input step. A new input during the read invalidates it.
        def named(method, params):
            if method != "GetCascadeTrajectorySteps":
                return host(method, params)
            assert params == dict(cascadeId=sid,stepOffset=1,disableRehydration=True)
            return dict(steps=[dict(userInput=dict(userConfig=dict(
                plannerConfig=dict(planModel="MODEL_NAMED"))))])
        update_input(input_step(555))
        with patch.object(w,"native",named):
            assert read() == selection("named","")
            with patch.object(w, "last_input", side_effect=[(1,555),(1,1534)]):
                assert read() is None
        for invalid in ("last_selected_agent_model: MODEL_UNKNOWN\n",
                        "last_selected_agent_model: MODEL_PLACEHOLDER_M534\n"*2):
            state.write_text(invalid)
            assert defaults() is None
        state.unlink()
        state.symlink_to(chat)
        assert defaults() is None
        state.unlink()

    # Production subprocess invocation with a private fake executable. Clearing
    # PATH and HOME here also keeps the recorder isolated from user settings.
    out = root/"argv.json"
    stub = root/"agentapi"
    stub.write_text('#!/usr/bin/python3 -I\nimport json,os,sys\nwith open(os.environ["OUT"],"x") as f:json.dump(sys.argv[1:],f)\n')
    stub.chmod(0o700)
    msg = "- item 'text' $(literal)\n- 第二行"
    def sent(who, full):
        flag = ["--model="+full] if full else []
        assert json.loads(out.read_text()) == ["send-message","--as-user",*flag,"--",who,msg]
        out.unlink()
        w.submission(who).unlink()
    start = dict(agent="agy", project=project, text=msg)
    send = dict(session_id=sid, text=msg)
    with patch.dict(os.environ, {"PATH":str(root), "HOME":str(root), "OUT":str(out)}, clear=True):
        with patch.dict(cfg, cfg34):
            state.write_text("last_selected_agent_model: MODEL_PLACEHOLDER_M535\n")
            fresh = rpc("start", **start)["created"]["id"]
            assert starts.pop() == "MODEL_PLACEHOLDER_M535"
            sent(fresh,"neon-xhigh")
            state.unlink()
        for bad in (dict(model="model-a",effort="high"), dict(model="model-a-extra"),
                    dict(model="unknown"), dict(model="dup"), dict(model="alias"),
                    dict(effort="low"), dict(model="solo",effort="low"), dict(model="pro"),
                    dict(model="model-a",effort="missing"), dict(model="model-a-max",effort="low")):
            rejected("start", **start, **bad)
            rejected("send", **send, **bad)
        assert not starts and not out.exists()
        for selection, chosen, enum in (({}, "solo", "SOLO"),
                                         (dict(model="model-a", effort="max"), "model-a-max", "MODEL_MAX")):
            created = rpc("start", **start, **selection)["created"]["id"]
            assert starts[-1] == enum
            sent(created, chosen)
            with patch.object(w, "current", return_value=("idle","completed",-1,"")):
                assert rpc("send", **send, **selection)
                sent(sid, chosen)
        with patch.object(w, "native", side_effect=AssertionError("do not override inherited model")):
            assert rpc("send", **send)
            sent(sid, "")
        assert rpc("send", **send, model="model-a",effort="low")
        sent(sid, "model-a-low")
        # A previously listed model can be disabled between display and send.
        with patch.dict(plans[0], disabled=True):
            rejected("send", **send, model="model-a",effort="low")
            rejected("start", **start, model="model-a",effort="low")
        with patch.dict(cfg, defaultOverrideModelConfig={}):
            rejected("start", **start)
        with patch.object(w, "current", side_effect=[("3","completed",4,""),("5","running",6,"")]):
            assert rpc("send", **send, model="solo") == {"busy":True}
        assert len(starts) == 2 and not out.exists()
        # A live catalog or scope may change while AGY allocates a new root.
        # Never start twice or send the first message to an uncertain target.
        for mode in ("catalog","project","child","steps","index","missing","owner"):
            def changing(method, params):
                result = host(method,params)
                if method == "GetConversationMetadata":
                    if mode == "catalog":
                        plans[2]["modelOrAlias"]["model"] = "DIFFERENT_ENUM"
                    if mode == "project":
                        result["metadata"]["projectId"] = uid()
                    if mode == "child":
                        result["metadata"]["parentConversationId"] = uid()
                    if mode == "steps":
                        result["numSteps"] = 1
                    if mode == "owner":
                        (root/"owner").write_text(uid())
                    if mode in ("index","missing"):
                        with sqlite3.connect(index) as db:
                            stmt = "DELETE FROM conversation_summaries" if mode=="missing" else "UPDATE conversation_summaries SET step_count=1"
                            db.execute(stmt+" WHERE conversation_id=?",(params["conversationId"],))
                return result
            before = len(starts)
            with patch.object(w,"native", changing),patch.dict(plans[2]["modelOrAlias"]):
                try:
                    rpc("start",**start,model="model-a",effort="max")
                except w.LinkFailure as exc:
                    assert exc.code == {"catalog":"model_changed", "owner":"scope_changed"}.get(mode, "session_unverified")
                else:
                    raise AssertionError("changed target accepted")
            assert len(starts)==before+1 and not out.exists()
    print("PASS scoped model.read, draft defaults, filtering, first-turn enum and isolated argv")

    models = w.ModelCatalog(dict(clientModelConfigs=[option("demo-"+str(i), "DEMO_"+str(i)) for i in range(150)]))
    assert len(models.models) == 150 and models.select({"model":"demo-149"}) == ("demo-149","DEMO_149")
