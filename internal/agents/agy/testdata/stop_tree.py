"""Verify the tree command on isolated synthetic root and child metadata."""
import json
from pathlib import Path
import sqlite3
import sys
import tempfile
import uuid
from unittest.mock import patch

plugin = Path(__file__).resolve().parents[1]/"plugin"
sid, child, other = (str(uuid.uuid4()) for _ in range(3))
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp).resolve()
    code = (plugin/"worker.py").read_text()
    for key, value in dict(SESSION=sid, ROOT=str(root), WRITE_ROOT="", NATIVE_STOP=True).items():
        code = code.replace("@@"+key+"@@", repr(value))
    (root/"worker.py").write_text(code)
    sys.path[:0] = [str(root), str(plugin)]
    import worker as w
    w.SOURCE = root
    (root/"enabled").write_text(sid)
    scope = root/"scope.json"
    scope.write_text("{}")
    index = root/"conversation_summaries.db"
    with sqlite3.connect(index) as db:
        db.execute("""CREATE TABLE conversation_summaries(conversation_id,project_id,status,step_count,
                      not_fully_idle,nesting_depth,source,killed)""")
        db.execute("INSERT INTO conversation_summaries VALUES(?,NULL,'CASCADE_RUN_STATUS_RUNNING',2,1,0,'',0)",(sid,))
    (root/"conversations").mkdir()
    with sqlite3.connect(root/"conversations"/(sid+".db")) as db:
        db.execute("CREATE TABLE steps(idx,step_type,status,step_payload)")
        db.execute("INSERT INTO steps VALUES(0,14,3,NULL),(1,15,2,NULL)")

    calls = []
    receipt = {"stoppedConversationIds":[sid,child]}
    def host(method, body):
        calls.append((method, body))
        return receipt if method == "ForceStopCascadeTree" else {}
    w.native = host
    def stop(target=sid, turn="0", tree=True):
        try:
            return w.dispatch(dict(op="stop", body=dict(session_id=target,turn_id=turn,all=tree)))
        except ValueError:
            return None
    assert not w.dispatch(dict(op="capabilities"))["stop_all"]
    assert not stop()
    assert stop(tree=False) and calls.pop()==("CancelCascadeInvocation",{"cascadeId":sid})
    scope.write_text('{"stop_all":true}')
    assert w.dispatch(dict(op="capabilities"))["stop_all"]
    assert not stop(target=other) and not stop(target=child) and not stop(turn="older")
    assert not stop(tree="true")
    with patch.object(w,"NATIVE_STOP",False):
        assert not w.dispatch(dict(op="capabilities"))["stop_all"] and not stop()
    for column, bad, good in (("source","cli",""),("nesting_depth",1,0),("killed",1,0)):
        with sqlite3.connect(index) as db:
            db.execute("UPDATE conversation_summaries SET "+column+"=?",(bad,))
        assert not stop()
        with sqlite3.connect(index) as db:
            db.execute("UPDATE conversation_summaries SET "+column+"=?",(good,))
    with patch.object(w,"current",side_effect=[("0","running",1,""),("2","running",3,"")]):
        assert not stop()
    assert not calls
    assert stop() and calls.pop()==("ForceStopCascadeTree",{"conversationId":sid})
    # An idle main response can have outstanding background steps.
    with sqlite3.connect(index) as db:
        db.execute("UPDATE conversation_summaries SET status='CASCADE_RUN_STATUS_IDLE'")
    receipt = {"stoppedConversationIds":[child]}
    assert not stop() and len(calls)==1
    with sqlite3.connect(index) as db:
        db.execute("UPDATE conversation_summaries SET not_fully_idle=0")
    assert not stop() and len(calls)==1
    # An actual AGY tool wait ends with status 6 on interruption. Continuing
    # starts a new user turn only after a fresh check of this exact step.
    with sqlite3.connect(root/"conversations"/(sid+".db")) as db:
        db.execute("INSERT INTO steps VALUES(2,132,6,NULL)")
    with sqlite3.connect(index) as db:
        db.execute("UPDATE conversation_summaries SET step_count=3")
    def resume(**changes):
        body = dict(session_id=sid,turn_id="0")
        body.update(changes)
        return w.dispatch(dict(op="continue",body=body))
    # Summary and steps can be updated independently. Neither an empty
    # index nor a stale cancelled answer proves the final wait has ended.
    def tail(count, kind, status, answer):
        with sqlite3.connect(index) as db:
            db.execute("UPDATE conversation_summaries SET step_count=?", (count,))
        with sqlite3.connect(root/"conversations"/(sid+".db")) as db:
            db.execute("UPDATE steps SET step_type=?, status=? WHERE idx=2", (kind,status))
            db.execute("UPDATE steps SET status=? WHERE idx=1", (answer,))
    with patch.object(w.subprocess, "run") as run:
        for count in (0,2,3):
            for answer in (3,6):
                tail(count,132,9,answer)
                for action in (resume,lambda: w.dispatch(dict(op="read",body=dict(session_id=sid))),
                               lambda: w.dispatch(dict(op="send",body=dict(session_id=sid,text="test")))):
                    try:
                        action()
                    except ValueError:
                        pass
                    else:
                        raise AssertionError("ambiguous turn must not be usable")
        tail(3,17,3,6)
        assert w.current(sid)[:2] == ("0","failed") and not resume()
        run.assert_not_called()
    tail(3,132,6,2)
    assert w.current(sid)[:2] == ("0","cancelled")
    with patch.object(w.subprocess, "run") as run:
        assert not resume(turn_id="stale") and not resume(text="execute") and not resume(choice="once")
        for state in ("cancelled","running","completed"):
            with patch.object(w,"current",side_effect=[("0","cancelled",1,""),("3",state,4,"")]):
                assert not resume()
        run.assert_not_called()
        run.return_value.returncode=0
        assert resume() is True and run.call_count==1
        cmd=run.call_args.args[0]
        assert cmd[:5]==["agentapi","send-message","--as-user","--",sid] and "请继续" in cmd[5]
        assert len(calls)==1 and not resume()
        with patch.object(w.time,"time",return_value=2**40):
            assert not resume() and run.call_count==1
    print("PASS root-only tree interruption, changed turn, child, acknowledgements and explicit non-replaying continuation")
