"""Native AGY project worktrees. Paths stay on the private Link connection."""
from dataclasses import dataclass
import json
import os
from pathlib import Path
import re
import stat
import uuid
from urllib.parse import unquote, urlsplit

from agy_wire import field, repeated
from bridge_ipc import readable, unique_fields
from link_platform import open_snapshot, private_data
from link_rpc import LinkFailure
from session_access import canonical, project_descriptor


def require(condition):
    if not condition:
        raise LinkFailure("worktree_unverified")


def git_folder(resources):
    items = resources["resources"]
    require(isinstance(items, list) and len(items) == 1 and set(items[0]) == {"gitFolder"})
    folder = items[0]["gitFolder"]
    require(isinstance(folder, dict) and set(folder) <= {"folderUri", "defaultBranch", "allowWrite"}
            and folder.get("allowWrite", True) is True)
    return folder


def environment_uri(entry, environment_id):
    """Resolve a single environment of this exact Desktop project."""
    require(canonical(environment_id))
    rows = entry["environments"]["environments"]
    require(isinstance(rows, list))
    target, = [row for row in rows if row.get("id") == environment_id]
    return git_folder(target["resources"])["folderUri"]


def directory(uri, actions):
    require(isinstance(uri, str) and uri.startswith("file:///") and readable(uri))
    parts = urlsplit(uri)
    raw = unquote(parts.path, errors="strict")
    root = Path(raw)
    require(not parts.netloc and not parts.query and not parts.fragment and readable(raw)
            and str(root) == raw and not raw.startswith("//") and root.resolve(strict=True) == root
            and root.is_dir() and root != root.parent and root != Path.home() and root not in Path.home().parents
            and root not in (actions.access.root, actions.access.root.parent, actions.index.source, actions.index.source.parent)
            and actions.access.root not in root.parents)
    st = root.stat()
    return str(root), f"{st.st_dev}:{st.st_ino}"


def linked_workspace(query, sid, entry, original, selected):
    # A Git diff may be read only for a checkout that passed this installation's
    # creation handshake. Re-read the Desktop binding on each page.
    path = query.access.root / ("created-" + sid)
    if not os.path.lexists(path):
        return
    receipt = json.loads(private_data(path), object_pairs_hook=unique_fields)
    require(isinstance(receipt, dict))
    proof = receipt.get("worktree")
    if proof is None:
        return
    project = entry["id"]
    owner = query.access.owner_id()
    require(owner and owner == proof["owner"] and proof["sid"] == sid and receipt["project"] == project
            and local_folder(entry, project)["folderUri"] == original)
    uri = environment_uri(entry, proof["environment"])
    require(selected == [uri] and uri != original)
    with query.index.db(query.index.source / "conversation_summaries.db") as conn:
        rows = conn.execute("""SELECT CASE WHEN length(raw_summary)<=1048576 THEN raw_summary END
            FROM conversation_summaries WHERE conversation_id=? LIMIT 2""", (sid,)).fetchall()
    (raw,), = rows
    meta = field(raw, 17, 2)
    require(field(raw, 4, 2) == proof["trajectory"].encode() and field(meta, 19, 2) == proof["environment"].encode()
            and field(meta, 18, 2) == project.encode() and field(meta, 6, 2) == sid.encode()
            and not field(meta, 5, 2) and not field(meta, 17, 0)
            and field(meta, 8, 2) is None and field(meta, 23, 2) is None
            and field(raw, 20, 0) in (None, 0, 18) and not any(field(raw, k, 0) for k in (23, 27, 33))
            and list(repeated(meta, 7, 2)) == [uri.encode()])
    root, identity = directory(original, query)
    child, linked_id = directory(uri, query)
    require(identity == proof["root_identity"] and linked_id == proof["child_identity"]
            and identity != linked_id)
    return dict(repository=root, repository_identity=identity, root=child, identity=linked_id)


def local_folder(entry, project):
    require(entry.get("id") == project and not entry.get("archived")
            and entry.get("sidecar") is None and entry.get("backendType") in (None, "BACKEND_TYPE_LOCAL"))
    return git_folder(entry["projectResources"])


def binding(actions, project):
    access = actions.access
    require(actions.private() and access.binding == "projects" and canonical(project))
    owner = access.owner_id()
    grant = access.scope()[0].get(project)
    require(owner and grant and grant.get("can_create") is True)
    path = access.project_directory() / (project + ".json")
    local = local_folder(project_descriptor(path), project)
    response = actions.native("ReadProjects", {"ids": [project]})
    require(isinstance(response, dict) and not response.get("failedIds")
            and not response.get("notFoundIds") and not response.get("errorMessages"))
    entry, = response["projects"]
    require(local_folder(entry, project) == local)
    root, identity = directory(local["folderUri"], actions)
    status = actions.native("GetProjectTrustStatus", {"projectId": project})["status"]
    require(status.get("isProjectTrusted") is True and not status.get("hasBlockedItems")
            and actions.private() and owner == access.owner_id() and grant == access.scope()[0].get(project))
    return dict(project=project, root=root, identity=identity, owner=owner), entry


def project_workspace(actions, body):
    require(body.get("agent") == "agy" and set(body) == {"agent", "project"})
    target, _ = binding(actions, body["project"])
    return {"worktree_root": target}


@dataclass
class Worktree:
    """A single-use, synchronous exchange. A dropped connection never falls back to the default environment."""
    peer: object
    project: str
    choice: dict
    dispatched: bool = False

    def verify(self, phase, sid=""):
        value = dict(self.root, phase=phase, worktree=self.choice)
        if phase != "create":
            value.update(child=self.child[0], child_identity=self.child[1])
        if sid:
            value["session_id"] = sid
        self.peer.wfile.write(json.dumps({"verify_worktree": value}).encode() + b"\n")
        line = self.peer.rfile.readline(128)
        # {"verified": false} unwinds the transaction. RPCHandler emits its
        # final worktree_unverified response after the project lock is released.
        require(line.endswith(b"\n") and json.loads(line) == {"verified": phase})

    def recheck(self, actions):
        root, entry = binding(actions, self.project)
        require(root == self.root and actions.access.scope()[0].get(self.project) == self.grant
                and directory(self.uri, actions) == self.child)
        return entry

    def prepare(self, actions, owner, item):
        self.root, entry = binding(actions, self.project)
        self.grant = item
        require(owner == self.root["owner"] and item == actions.access.scope()[0].get(self.project))
        folder = local_folder(entry, self.project)
        self.env = str(uuid.uuid4())
        name = "tapit-" + self.env
        self.verify("create")
        # Reject accidental reuse of an already registered sibling checkout,
        # even when it currently has the requested commit.
        admin = Path(self.root["root"]) / ".git" / "worktrees"
        existing = set()
        if os.path.lexists(admin):
            require(admin.resolve(strict=True) == admin and admin.is_dir())
            for child in admin.iterdir():
                require(len(existing) < 4096)
                existing.add(child.name)
        require(actions.private() and actions.access.owner_id() == owner
                and actions.access.scope()[0].get(self.project) == item)
        self.dispatched = True
        result = actions.native("CreateWorktree", {
            "repoUri": folder["folderUri"], "worktreeName": name, "baseBranchName": self.choice["base"]})
        require(isinstance(result, dict) and result.get("worktreeName") == name)
        self.uri = result["worktreeDirUri"]
        self.child = directory(self.uri, actions)
        require(self.child[1] != self.root["identity"])
        self.verify("bind")
        marker = Path(self.child[0]) / ".git"
        with open_snapshot(marker) as stream:
            require(stat.S_ISREG(os.fstat(stream.fileno()).st_mode))
            marker_text = stream.read(8193)
        require(len(marker_text) <= 8192 and marker_text.startswith(b"gitdir: "))
        target = (marker.parent / marker_text[8:].decode().rstrip("\r\n")).resolve(strict=True)
        require(target.parent == admin and target.name not in existing)

        # Keep the original project. Add one isolated environment without
        # changing the project's default folders, branch or permissions.
        current = self.recheck(actions)
        require(local_folder(current, self.project) == folder)
        for env in current.get("environments", {}).get("environments", []):
            require(env.get("id") != self.env and env.get("name") != name)
        resource = {"gitFolder": dict(folder, folderUri=self.uri)}
        environment = dict(id=self.env, name=name, resources={"resources": [resource]})
        require(actions.native("AddEnvironmentToProject", {
            "projectId": self.project, "environment": environment}) == {})
        require(environment_uri(self.recheck(actions), self.env) == self.uri)
        return {"projectId": self.project, "environmentId": self.env}

    def check_start(self, result):
        info = result["projectEnvInfo"]
        require(info.get("environmentId") == self.env and not info.get("warning")
                and info.get("workspaceUris") == [self.uri]
                and result.get("workspaceUris", [self.uri]) == [self.uri]
                and result.get("projectId", self.project) == self.project)

    def check_session(self, actions, sid, observed, trajectory, host_root):
        require(canonical(trajectory) and host_root(observed, sid, self.project, 0, trajectory))
        meta = observed["metadata"]
        require(meta.get("workspaceUris") == [self.uri] and meta.get("environmentId") == self.env)
        # Both sources must agree before any preset mutation and before send.
        with actions.index.db(actions.index.source / "conversation_summaries.db") as conn:
            rows = conn.execute("""SELECT project_id, workspace_uris FROM conversation_summaries
                WHERE conversation_id=? AND length(workspace_uris)<=65536 LIMIT 2""", (sid,)).fetchall()
        require(len(rows) == 1 and rows[0][0] == self.project and json.loads(rows[0][1]) == [self.uri])

    def confirm(self, actions, sid, first, host_root):
        require(environment_uri(self.recheck(actions), self.env) == self.uri)
        latest = actions.native("GetConversationMetadata", {"conversationId": sid})
        trajectory = first["trajectoryId"]
        self.check_session(actions, sid, latest, trajectory, host_root)
        self.verify("send", sid)
        require(actions.private() and actions.access.owner_id() == self.root["owner"]
                and actions.access.scope()[0].get(self.project) == self.grant
                and actions.authorized(sid) and actions.current(sid)[0] == "idle"
                and directory(self.uri, actions) == self.child and not actions.submissions.read(sid))
        return dict(sid=sid, owner=self.root["owner"], trajectory=trajectory, environment=self.env,
                    root_identity=self.root["identity"], child_identity=self.child[1])


def start_worktree(actions, body, peer):
    # No branch, URI, ID or payload from a phone ever selects an environment.
    # The branch is checked by the daemon against the project before creation.
    require(isinstance(body, dict) and actions.private() and canonical(body.get("project")))
    choice = body.get("worktree")
    require(isinstance(choice, dict) and set(choice) == {"base", "revision"}
            and isinstance(choice["base"], str) and readable(choice["base"])
            and 0 < len(choice["base"].encode()) <= 512 and not choice["base"].startswith("-")
            and isinstance(choice["revision"], str)
            and re.fullmatch(r"[0-9a-f]{40}(?:[0-9a-f]{24})?", choice["revision"]))
    with actions.operations.enter(("start", body["project"])) as acquired:
        if not acquired:
            return {"not_submitted": True}
        transaction = Worktree(peer, body["project"], choice)
        # Link normally allows three seconds per read. A Git inspection plus
        # linked checkout verification may legitimately need a few seconds more.
        peer.connection.settimeout(12)
        try:
            return actions.new_session(body, worktree=transaction)
        except Exception as exc:
            if not transaction.dispatched:
                exc.not_submitted = True
            raise
