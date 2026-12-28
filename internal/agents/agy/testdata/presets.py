"""Exercise the shipped worker on a private synthetic summary and a recording host."""
import json
import sqlite3
import sys
import tempfile
import uuid
from pathlib import Path
from unittest.mock import patch

plugin = Path(__file__).resolve().parents[1] / "plugin"
sid, project = str(uuid.uuid4()), str(uuid.uuid4())
prefix = "AGENT_PERMISSION_PRESET_"
writes = []
global_name = "TURBO"
project_name = "UNSPECIFIED"


def summary(tag, extra=b""):
    # summary.trajectory_id, annotations.permission_preset
    ann = (b"" if tag is None else b"\x98\x01" + bytes([tag])) + extra
    return b"\x22\x24" + sid.encode() + b"\x7a" + bytes([len(ann)]) + ann


with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp).resolve()
    code = (plugin / "worker.py").read_text()
    for k, v in dict(SESSION=sid, ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=False).items():
        code = code.replace("@@" + k + "@@", repr(v))
    (root / "worker.py").write_text(code)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w

    w.SOURCE = root
    (root / "enabled").write_text(sid)
    scope = root / "scope.json"
    scope.write_text("{}")
    scope.chmod(0o600)
    sql = sqlite3.connect(root / "conversation_summaries.db")
    sql.execute("""create table conversation_summaries(conversation_id, project_id, status, step_count,
        not_fully_idle, last_modified_time, raw_summary, nesting_depth, source, killed)""")
    sql.execute("insert into conversation_summaries values (?,null,'CASCADE_RUN_STATUS_IDLE',0,0,1,?,0,'',0)",
                (sid, summary(None)))
    sql.commit()

    def update(**attributes):
        for field, value in attributes.items():
            sql.execute("update conversation_summaries set " + field + "=?", (value,))
        sql.commit()

    def native(method, params):
        if method == "GetPermissionSettings":
            assert params == {}
            return dict(globalPreset=prefix + global_name, globalGrants={"hidden": True})
        if method == "ReadProjects":
            assert params == {"ids": [project]}
            return dict(projects=[dict(id=project, settings=dict(permissionPreset=prefix + project_name))])
        assert method == "UpdateConversationAnnotations"
        preset = params["annotations"]["permissionPreset"]
        assert params == dict(cascadeId=sid, mergeAnnotations=True, annotations=dict(permissionPreset=preset))
        writes.append(preset)
        update(raw_summary=summary({prefix + "AUTO": 6, prefix + "DEFAULT": 1, prefix + "TURBO": 3, prefix + "UNSPECIFIED": None}[preset]))
        return {}

    w.native = native

    def read():
        response = w.dispatch(dict(op="permission.read", body=dict(session_id=sid)))["preset"]
        assert set(response) == {"session_id", "mode", "revision", "choices"}
        return response

    def change(old, mode):
        return w.dispatch(dict(op="permission.set", body=dict(session_id=sid, revision=old["revision"], mode=mode)))

    assert not w.dispatch(dict(op="capabilities"))["switch_presets"]
    assert w.dispatch(dict(op="read", body=dict(session_id=sid)))["delta"]["turn_id"] == "idle"
    old = read()
    assert old["mode"] == "turbo" and old["choices"] == []
    assert change(old, "review") is None
    update(project_id="outside-of-project")
    inherited=w.dispatch(dict(op="permission.read",body=dict(session_id=sid,include_origin=True)))["preset"]
    assert inherited["mode"]=="turbo" and inherited["origin"]=="global" and not inherited["choices"]
    update(project_id="outside-of-project-other")
    try:
        read()
    except ValueError:
        pass
    else:
        raise AssertionError("unrecognized project treated as unassigned")
    update(project_id=None)
    scope.write_text('{"permission_switch":true,"permission_modes":["review","auto"]}')
    assert w.dispatch(dict(op="capabilities"))["switch_presets"]
    assert change(old, "review") is None
    update(project_id=project)
    assert read()["mode"] == "turbo"
    project_name = "AUTO"
    assert read()["mode"] == "auto"
    for tag, expected in [(1, "review"), (2, "review"), (3, "turbo"), (6, "auto"), (0, "auto")]:
        update(raw_summary=summary(tag))
        value = read()
        assert value["mode"] == expected and value["choices"] == ["review", "auto"]
        assert change(value, "turbo") is None
    assert not writes
    old = read()
    update(raw_summary=summary(1))
    assert change(old, "review") is None
    old = read()
    assert change(old, "auto")["preset"]["mode"] == "auto"
    assert change(old, "review") is None
    assert change(read(), "review")["preset"]["mode"] == "review"
    assert writes == [prefix + "AUTO", prefix + "DEFAULT"]
    old = read()
    update(not_fully_idle=1)
    assert read()["choices"] == [] and change(old, "auto") is None
    update(not_fully_idle=0)
    update(raw_summary=summary(1)+b"\x42\x01a")
    assert read()["choices"] == []
    for bad in (summary(8), summary(2, b"\x98\1\6"), summary(1, b"\x20\1"),
                summary(6)[:-1], b"\0", b""):
        update(raw_summary=bad)
        try:
            read()
        except (ValueError, IndexError, KeyError):
            pass
        else:
            raise AssertionError("accepted unknown, duplicate, archived or malformed preset")
    update(raw_summary=summary(1))
    old = read()
    with patch.object(w, "native", side_effect=TimeoutError()) as host:
        try:
            change(old, "auto")
        except TimeoutError:
            pass
        else:
            raise AssertionError("ambiguous write accepted")
        assert host.call_count == 1
    assert change(old, "auto") is None
    assert len(writes) == 2
    scope.write_text(json.dumps(dict(permission_switch=True, permission_modes=["review","auto","turbo"])))
    assert read()["choices"] == ["review","auto","turbo"]
    assert change(read(), "turbo")["preset"]["mode"] == "turbo"
    assert change(read(), "review")["preset"]["mode"] == "review"
    def origin():
        return w.dispatch(dict(op="permission.read", body=dict(session_id=sid, include_origin=True)))["preset"]

    def inherit(snapshot):
        return w.dispatch(dict(op="permission.set",body=dict(session_id=sid, revision=snapshot["revision"],
                          mode=snapshot["default_mode"], include_origin=True, reset_to_default=True)))

    choice = origin()
    assert choice["origin"] == "conversation" and choice["default_mode"] == "auto"
    project_name = "TURBO"
    before = len(writes)
    assert inherit(choice) is None and len(writes) == before
    reset = inherit(origin())["preset"]
    assert reset["origin"] == "project" and reset["mode"] == reset["default_mode"] == "turbo"
    assert writes[-1] == prefix + "UNSPECIFIED"
    update(project_id=None)
    assert origin()["origin"] == "global"
    assert "origin" not in read()
    option = {"modelOrAlias": {"model": "NATIVE"}, "modelId": "test-low"}
    cfg = dict(defaultOverrideModelConfig=option, clientModelConfigs=[option])
    assert w.ModelCatalog(cfg).select({}) == ("test-low", "NATIVE")
    for choices in ([], [dict(option, disabled=True)], [option, option], [dict(option, modelId="--bad")]):
        try:
            w.ModelCatalog(dict(cfg, clientModelConfigs=choices)).select({})
        except ValueError:
            pass
        else:
            raise AssertionError("guessed an unavailable model")
    sql.close()
    print("PASS isolated AGY presets, inheritance, revisions, pending work, read-only, first-turn model")
