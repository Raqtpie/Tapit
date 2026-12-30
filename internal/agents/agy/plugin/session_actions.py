"""Single-attempt session creation, turn submission and scoped host mutations."""
from collections import OrderedDict
from dataclasses import dataclass
import hashlib
import json
import os
import sqlite3
import subprocess
import threading
import time
from typing import Callable

from agy_wire import field
from bridge_ipc import Operations
from catalog import model_id
from link_rpc import LinkFailure, created_metadata, metadata_tool
from presets import idle_root, initial_preset
from session_access import GENERAL, OUTSIDE, SessionAccess, atomic, canonical
from session_index import SessionIndex, annotation_index
from submissions import SUBMISSION_TTL, Submissions


def host_root(result, sid, project, count, trajectory):
    meta = result.get("metadata") if isinstance(result, dict) else None
    return (isinstance(meta, dict) and meta.get("rootConversationId") == sid
            and result.get("trajectoryId") == trajectory
            and type(result.get("numSteps", 0)) is int and result.get("numSteps", 0) == count
            and meta.get("parentConversationId") in (None, "")
            and type(meta.get("nestingDepth", 0)) is int and meta.get("nestingDepth", 0) == 0
            and all(meta.get(k, sid) == sid for k in ("conversationId", "cascadeId", "id"))
            and all(meta.get(k) is None for k in ("remoteControlDetails", "subagentSpec", "cloudOptions"))
            and (meta.get("projectId") in (None, "", OUTSIDE) and not meta.get("projectEnvConfig")
                 if project == GENERAL else meta.get("projectId") == project))


def valid_text(text):
    return isinstance(text,str) and bool(text.strip()) and len(text.encode())<=16384 and "\x00" not in text


def submit_message(submissions, sid, text, model, base):
    if not valid_text(text):return False
    cmd = ["agentapi", "send-message", "--as-user"]
    if model:
        if not model_id(model):
            return False
        cmd.append("--model=" + model)
    submissions.record(sid, text, base)
    p = subprocess.run(cmd + ["--", sid, text], timeout=12, stdin=subprocess.DEVNULL,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if p.returncode != 0:
        raise LinkFailure("send_unconfirmed")
    return True


# A destructive request can use only a recent offer for this exact index
# revision. Also claim the revision in Link's private directory before the
# single native write. A lost acknowledgement must survive a Link restart.
class ManagementOffers:
    def __init__(self):
        self.pending = OrderedDict()
        self.lock = threading.Lock()


@dataclass(frozen=True)
class SessionActions:
    """Per-request dependencies. Receipts, serialization and offers span requests."""
    access: SessionAccess
    index: SessionIndex
    submissions: Submissions
    operations: Operations
    offers: ManagementOffers
    private: Callable
    authorized: Callable
    current: Callable
    native: Callable
    select_model: Callable
    send: Callable

    def confirm_initial(self, sid, project, owner, item, mode, result):
        trajectory = result.get("trajectoryId")
        if not canonical(trajectory) or not host_root(result, sid, project, 0, trajectory):
            raise ValueError()

        def check():
            if (not self.private() or self.access.owner_id() != owner or self.access.scope()[0].get(project) != item
                    or not self.authorized(sid) or mode not in self.access.delegated_modes()):
                raise ValueError()
            pid, count, _, raw = self.index.root_row(sid)
            actual, preset = idle_root(raw, sid, project, count, OUTSIDE)
            if (pid != project or count or actual != trajectory or self.current(sid)[0] != "idle"
                    or self.submissions.read(sid)):
                raise ValueError()
            return preset

        initial_preset(self.native, sid, mode, check)
        live = self.native("GetConversationMetadata", {"conversationId": sid})
        if not host_root(live, sid, project, 0, trajectory) or check() != mode:
            raise ValueError()

    def verify_empty(self, sid, project, result):
        # agentapi reports the root and project, not a live trajectory/count.
        # Require independent proof from the unique idle Desktop row, raw
        # summary and step store under the same lock as the first submission.
        row = self.index.root_row(sid)
        if not row or row[0] != project or row[1] != 0:
            raise ValueError()
        trajectory, _ = idle_root(row[3], sid, project, row[1], OUTSIDE)
        if (("trajectoryId" in result and result["trajectoryId"] != trajectory)
                or self.current(sid) != ("idle", "completed", -1, "")
                or self.submissions.read(sid) or self.index.root_row(sid) != row):
            raise ValueError()

    def new_session(self, body, attempted=None, worktree=None):
        if ("worktree" in body) != (worktree is not None):
            raise LinkFailure("worktree_unverified")
        projects,redact=self.access.scope()
        project=body.get("project")
        item=projects.get(project)
        if not item or item.get("can_create") is not True or body.get("agent")!="agy":
            raise LinkFailure("project_unavailable")
        mode = body.get("permission", "")
        if not isinstance(mode, str) or mode and (mode not in self.access.delegated_modes() or not self.index.supports_annotations(self.access.owner_id)):
            raise LinkFailure("preset_unverified")
        text=body.get("text","")
        if not valid_text(text):
            raise LinkFailure("invalid_text")
        owner=self.access.owner_id()
        if not owner:
            raise LinkFailure("scope_changed")
        request={"source":"CORTEX_TRAJECTORY_SOURCE_JETBOX"}
        if project!=GENERAL:
            checked=self.native("ReadProjects",{"ids":[project]})
            if not isinstance(checked, dict) or not isinstance(checked.get("projects"), list) or len(checked["projects"]) != 1:
                raise LinkFailure("project_unavailable")
            entry,=checked["projects"]
            if (entry.get("id")!=project or entry.get("archived") or entry.get("sidecar") is not None
                    or checked.get("failedIds")):
                raise LinkFailure("project_unavailable")
            if worktree is None:
                request["projectEnvConfig"]={"projectId":project,"defaultProjectEnvironment":{}}
        # The desktop allocates using a native enum; agentapi sends using its
        # concrete model ID. Both must identify the exact same available variant.
        model, request["requestedModel"] = self.select_model(body)
        with self.index.db(self.index.source/"conversation_summaries.db")as conn:
            # The helper is sufficient only if we can prove the new target
            # is empty locally. Worktrees and presets require live trajectory IDs.
            can_use_helper = not mode and worktree is None and annotation_index(conn)
            # Only IDs are needed to exclude reuse. No private titles or bodies.
            if project==GENERAL or mode or worktree is not None:
                prior={r[0]for r in conn.execute("SELECT conversation_id FROM conversation_summaries")}
            else:
                prior={r[0]for r in conn.execute("SELECT conversation_id FROM conversation_summaries WHERE project_id=?",(project,))}
        reader = metadata_tool() if can_use_helper else None
        if (not self.private() or self.access.owner_id()!=owner or self.access.scope()[0].get(project)!=item
                or mode and mode not in self.access.delegated_modes()):
            raise LinkFailure("scope_changed")
        if worktree is not None:
            request["projectEnvConfig"] = worktree.prepare(self, owner, item)
        result=self.native("StartCascade",request)
        if not isinstance(result,dict):
            raise LinkFailure("start_unconfirmed")
        sid=result.get("cascadeId")
        if (not canonical(sid) or sid in prior or result.get("conversationId",sid)!=sid
                or result.get("rootConversationId",sid)!=sid):
            raise LinkFailure("start_unconfirmed")
        if project==GENERAL and (result.get("projectId") not in (None,"",OUTSIDE) or result.get("projectEnvConfig")):
            raise LinkFailure("session_unverified")
        if worktree is not None:
            worktree.check_start(result)
        result = (created_metadata(reader, sid) if reader else
                  self.native("GetConversationMetadata", {"conversationId": sid}))
        # Once the host allocates an ID, never retry creation or submission automatically.
        # A catalog change during allocation must not silently redirect the prompt.
        if self.select_model(body) != (model, request["requestedModel"]):
            raise LinkFailure("model_changed")
        if not self.index.fresh_session(sid, project, result):
            raise LinkFailure("session_unverified")
        if worktree is not None:
            worktree.check_session(self, sid, result, result["trajectoryId"], host_root)
        if not self.private() or self.access.owner_id()!=owner or self.access.scope()[0].get(project)!=item:
            raise LinkFailure("scope_changed")
        # Serialize with send, permission.set and session.manage even before the
        # first message. The general approval hook needs its binding during send.
        with self.operations.enter(("turn", sid)) as acquired:
            if not acquired:
                raise LinkFailure("session_unverified")
            if project == GENERAL:
                marker = self.access.general_record(sid)
                try:
                    atomic(marker, dict(id=sid, project=GENERAL, owner=owner), exclusive=True)
                except FileExistsError as exc:
                    raise LinkFailure("session_unverified") from exc
            sent = False
            try:
                if not self.authorized(sid):
                    raise LinkFailure("scope_changed")
                if reader:
                    try:
                        self.verify_empty(sid, project, result)
                    except (TypeError, ValueError) as exc:
                        raise LinkFailure("session_unverified") from exc
                    if not self.private() or self.access.owner_id() != owner or not self.authorized(sid):
                        raise LinkFailure("scope_changed")
                if mode:
                    try:
                        self.confirm_initial(sid, project, owner, item, mode, result)
                    except Exception as exc:
                        raise LinkFailure("preset_unverified") from exc
                if project != GENERAL:
                    receipt = {"project": project, "at": time.time()}
                    if worktree is not None:
                        receipt["worktree"] = worktree.confirm(self, sid, result, host_root)
                    atomic(self.access.root/("created-"+sid), receipt)
                if attempted is not None:
                    attempted.append(True)
                sent = self.send(sid, text, model, base="new")
            finally:
                if not sent and project == GENERAL and self.access.registered(sid, owner):
                    marker.unlink(missing_ok=True)
            if not sent or project == GENERAL and (not self.private() or self.access.owner_id() != owner or not self.authorized(sid)):
                raise LinkFailure("send_unconfirmed")
        short=" ".join(text.split())
        title="Tapit 新会话" if redact else short[:22]+("…" if len(short)>22 else "")
        return {"created":{"id":sid,"project":project,"title":title,"created":True}}

    def send_existing(self, body, sid, turn, state, step, continued):
        # A continue request is bound to the stopped turn. Do not silently
        # turn it into a send against a newer, already-idle desktop turn.
        if continued is not None and (turn, state) != (continued, "cancelled"):
            return None
        if state == "running":
            return {"busy": True}
        if continued is not None and self.submissions.continued_before(sid, continued):
            return None
        last = self.submissions.read(sid)
        if last:
            if continued is not None and last["base"] == continued:
                return None  # No replay of an ambiguous prior continuation.
            if (last["base"] == turn or (last["base"]=="new" and turn in ("idle","0") and step==-1)) and time.time()-last["at"] < 20:
                return {"busy": True}
        if not valid_text(body.get("text")):
            return None
        # Existing turns may inherit the conversation's model without
        # consulting a catalog. A first turn always requires an exact ID.
        model = ""
        if turn == "idle" or body.get("model", "") != "" or body.get("effort", "") != "":
            model, _ = self.select_model(body)
            if not self.private() or not self.authorized(sid) or self.current(sid)[:2] != (turn, state):
                return {"busy": True}
        return True if self.send(sid, body["text"], model, base=turn) else None

    def cancel_turn(self, sid, turn, tree=False):
        if not self.access.native_stop or type(tree) is not bool or not canonical(sid):
            return False
        if tree and not self.access.tree_enabled():
            return False
        # Even an explicitly bound ID must still resolve to an active desktop root.
        # metadata rejects nested conversations, CLI sources, killed or duplicate rows.
        if not self.private() or not self.authorized(sid) or self.current(sid)[:2] != (turn, "running"):
            return False
        if tree:
            result = self.native("ForceStopCascadeTree", {"conversationId": sid})
            stopped = result.get("stoppedConversationIds") if isinstance(result, dict) else None
            ok = isinstance(stopped, list) and sid in stopped and all(canonical(i) for i in stopped)
        else:
            ok = isinstance(self.native("CancelCascadeInvocation", {"cascadeId": sid}), dict)
        return ok  # An acknowledgement only, never proof of process termination.

    def idle_for_switch(self, sid):
        last = self.submissions.read(sid)
        if last:
            if time.time() - last["at"] < 20:
                turn = self.current(sid)[0]
                if last["base"] == turn or (last["base"] == "new" and turn == "idle"):
                    return False
        return True

    def sweep_submissions(self, stopped):
        # Cleanup must also run if the phone disappears before the turn ends.
        # No query runs on the socket listener, and a busy/unknown snapshot is
        # retried on a later sweep. Do not inspect unrelated conversations.
        for prefix in ("submission-", "resume-"):
            for path in self.access.root.glob(prefix+"*"):
                if stopped.is_set() or not self.private():
                    return
                sid = path.name[len(prefix):]
                try:
                    if not canonical(sid) or not self.authorized(sid):
                        continue
                    previous = self.submissions.read(sid) if prefix == "submission-" else None
                    if previous and time.time() - previous.get("at", 0) < SUBMISSION_TTL:
                        continue
                    turn, state, step, _ = self.current(sid)
                    if stopped.is_set() or not self.private():
                        return
                    if previous:
                        self.submissions.retire(sid, previous, turn, state, step)
                    else:
                        self.submissions.retire_continue(sid, turn)
                except (ValueError, TypeError, OSError, sqlite3.Error):
                    continue

    def manage_revision(self, owner, sid, project, count, modified, raw):
        if not owner or not canonical(sid) or not (canonical(project) or project == GENERAL):
            raise ValueError()
        trajectory, _ = idle_root(raw, sid, project, count, OUTSIDE)
        binding = json.dumps([owner, sid, project, count, modified]).encode()
        digest = hashlib.sha256(binding + raw).hexdigest()
        return trajectory, self.access.root / ("managed-" + digest)

    def offer_management(self, owner, sid, project, count, modified, raw):
        try:
            _, receipt = self.manage_revision(owner, sid, project, count, modified, raw)
            if os.path.lexists(receipt) or self.submissions.read(sid):
                return False
        except (TypeError, ValueError, AttributeError, OSError):
            return False
        with self.offers.lock:
            self.offers.pending[sid] = (receipt, time.monotonic())
            self.offers.pending.move_to_end(sid)
            if len(self.offers.pending) > 4096:
                self.offers.pending.popitem(last=False)
        return True

    def manage_session(self, body):
        sid, project, action = body["session_id"], body.get("project"), body.get("action")
        keys = {"session_id", "project", "action", "confirmed"}
        if action == "rename":
            keys.add("title")
            title = body.get("title")
            if (not isinstance(title, str) or not title or len(title) > 256 or title.strip() != title
                    or any(ord(c)<32 or 127<=ord(c)<=159 for c in title)):
                return
        if (set(body) != keys or body["confirmed"] is not True
                or action not in ("archive", "delete", "rename") or not canonical(sid)
                or not (canonical(project) or project == GENERAL)):
            return
        with self.offers.lock:
            offer = self.offers.pending.pop(sid, None)
        if not offer or time.monotonic() - offer[1] > 120:
            return
        owner = self.access.owner_id()
        row = self.index.root_row(sid)
        if not row or row[0] != project:
            return
        trajectory, receipt = self.manage_revision(owner, sid, *row)
        if receipt != offer[0] or os.path.lexists(receipt):
            return
        if project != GENERAL:
            reply = self.native("ReadProjects", {"ids": [project]})
            item, = reply["projects"]
            if (reply.get("failedIds") or item.get("id") != project or item.get("archived")
                    or item.get("sidecar") is not None):
                return
        result = self.native("GetConversationMetadata", {"conversationId": sid})
        if not host_root(result, sid, project, row[1], trajectory):
            return
        turn, state, step, _ = self.current(sid)
        previous = self.submissions.read(sid)
        if (state == "running" or previous and self.submissions.active(sid, previous, turn, state, step)
                or not self.private() or self.access.owner_id() != owner or not self.authorized(sid) or self.index.root_row(sid) != row):
            return
        atomic(receipt, {"action": action}, exclusive=True)
        if action in ("archive", "rename"):
            patch = {"title": title} if action == "rename" else {"archived": True}
            result = self.native("UpdateConversationAnnotations", {
                "cascadeId": sid, "mergeAnnotations": True, "annotations": patch})
        else:
            result = self.native("DeleteCascadeTrajectory", {"cascadeId": sid})
        if result != {}:
            return
        deadline = time.monotonic() + 2.5
        while self.private() and self.access.owner_id() == owner:
            now = self.index.root_row(sid)
            if action == "delete" and now is None:
                break
            if not now or now[:2] != row[:2] or field(now[3], 4, 2) != trajectory.encode():
                return
            if action == "rename" and self.index.title_matches(sid, title):
                break
            if action == "archive" and field(field(now[3], 15, 2) or b"", 4, 0) == 1:
                break
            if time.monotonic() >= deadline:
                return
            time.sleep(.08)
        else:
            return
        return dict(managed=True, id=sid, project=project)
