"""Scoped catalog pages, visible history, model settings and workspace metadata."""
from dataclasses import dataclass
import json
import os
from pathlib import Path
import stat
from urllib.parse import unquote, urlsplit

from bridge_ipc import readable, unique_fields
from link_platform import open_snapshot
from presets import archived
from session_access import GENERAL, OUTSIDE, SessionAccess, canonical, project_descriptor
from session_index import SessionIndex, annotation_index, indexed_project, root_filter
from session_model import restored_selection, start_selection
from session_worktree import linked_workspace


@dataclass(frozen=True)
class SessionQuery:
    index: SessionIndex
    access: SessionAccess

    def listing(self, body, offer_management, waiting_for_input, available_catalog):
        projects, redact, discover, _ = self.access.catalog_scope()
        selected=body.get("project","")
        if body.get("agent")!="agy":return None
        reserved=set()
        admitted=set()
        if self.access.binding=="projects":
            if (not projects and not discover) or (selected and selected not in projects):
                return None
            targets=[selected] if selected else list(projects)
            ids=[p for p in targets if p!=GENERAL]
            # Filter before ordering, LIMIT or OFFSET. Unrelated private sessions
            # cannot affect page lengths, activity counts or the "more" flag.
            reserved={p.name[len("general-"):] for p in self.access.root.glob("general-*")}
            clauses=[]
            if ids:
                named="project_id IN ("+",".join("?" for _ in ids)+")"
                if reserved:named+=" AND NOT tapit_reserved(conversation_id)"
                clauses.append(named)
            if GENERAL in targets:
                owner=self.access.owner_id()
                admitted={sid for sid in reserved if self.access.registered(sid,owner)}
                direct = "{project}=?"
                ids.append(OUTSIDE)
                if reserved:
                    direct += " AND NOT tapit_reserved(conversation_id)"
                clauses.append(direct)
                if admitted:
                    clauses.append("coalesce(project_id,'') IN ('',?) AND tapit_admitted(conversation_id)")
                    ids.append(OUTSIDE)
            cond="("+" OR ".join(clauses)+")" if clauses else ""
        else:
            if selected==GENERAL:return None
            cond="conversation_id=?"
            ids=[self.access.binding]
        off=body.get("offset",0)
        if type(off) is not int or off<0:return None
        title_field="''" if redact else "substr(title,1,120)"
        activity=body.get("include_activity") is True
        query=("SELECT conversation_id,{project},"+title_field+",step_count,status,not_fully_idle,"
               "last_modified_time,{summary} FROM conversation_summaries "
               "WHERE nesting_depth=0 AND coalesce(source,'')='' AND coalesce(killed,0)=0 AND "+cond)
        rows=[]
        owner = self.access.owner_id()
        annotations = False
        if cond:
            with self.index.catalog(self.access.binding == "projects") as conn:
                if conn is None:
                    # An index is needed to prove that StartCascade returns a
                    # fresh ID. Only list the projects until that check is possible.
                    visible = [dict(id=p["id"], name=p["name"], can_create=False) for p in projects.values()]
                    return {"snapshot": dict(agent="agy", projects=visible, models=[], sessions=[], more=False)}
                if reserved:conn.create_function("tapit_reserved",1,reserved.__contains__)
                if admitted:conn.create_function("tapit_admitted",1,admitted.__contains__)
                # Invalid IDs must not consume a page slot or shift the next offset.
                conn.create_function("tapit_id",1,canonical)
                annotations = annotation_index(conn)
                summary = "NULL"
                if annotations:
                    summary = "CASE WHEN length(raw_summary)<=1048576 THEN raw_summary END"
                    conn.create_function("tapit_archived", 1, archived)
                    query += " AND NOT tapit_archived({summary})"
                query = query.format(project=indexed_project(conn), summary=summary) + root_filter(conn)
                query += " AND tapit_id(conversation_id) ORDER BY last_modified_time DESC,conversation_id LIMIT 101 OFFSET ?"
                for sid, pid, title, count, status, busy, modified, raw in conn.execute(query, (*ids, off)):
                    project = GENERAL if sid in admitted or pid == OUTSIDE else pid
                    can_manage = (len(rows) < 100 and raw and status == "CASCADE_RUN_STATUS_IDLE" and busy == 0
                                  and (not selected or selected == project)
                                  and pid != GENERAL
                                  and offer_management(owner, sid, project, count, modified, raw))
                    rows.append((sid, pid, title, count, status, busy, bool(can_manage)))
        entries=[]
        # Only local activity hints. Never load an individual transcript or
        # forward an approval payload while listing sessions.
        for pos,(sid,project,title,count,status,busy,can_manage) in enumerate(rows[:100],off+1):
            if sid in admitted or project==OUTSIDE:project=GENERAL if self.access.binding=="projects" else ""
            if selected and project!=selected:continue
            created=sid in admitted or (self.access.root/("created-"+sid)).is_file()
            label=("Tapit 新会话" if created else "会话 %02d"%pos)if redact else title
            info=dict(id=sid,title=label or "未命名会话",project=project or "",steps=count or 0,created=created)
            if can_manage:
                info.update(can_archive=True, can_delete=True, can_rename=True)
            if activity:
                if status=="CASCADE_RUN_STATUS_IDLE" and not busy:
                    info["activity"]="idle"
                elif status == "CASCADE_RUN_STATUS_RUNNING" and waiting_for_input(sid):
                    info["activity"]="pending"
                elif busy or status=="CASCADE_RUN_STATUS_RUNNING":
                    info["activity"]="running"
                else:
                    info["activity"]="unknown"
            entries.append(info)
        catalog = available_catalog() if projects or self.access.binding != "projects" else None
        modes = self.access.delegated_modes() if annotations and owner and catalog else ()
        for item in projects.values():
            item.pop("start_permissions", None)
            if modes and item.get("can_create") is True:
                item["start_permissions"] = list(modes)
        result = dict(agent="agy", projects=list(projects.values()), models=catalog.models if catalog else [],
                      sessions=entries, more=len(rows)>100)
        if (not off and catalog and body.get("include_start_default") is True
                and any(p.get("can_create") is True and (not selected or p["id"] == selected)
                        for p in projects.values())):
            default = start_selection(catalog, self.index.source)
            if default:
                result["start_default"] = default
        return {"snapshot": result}

    def workspace(self, sid, turn, paths):
        # The phone never chooses a root or file. A named project grant, a
        # unique Desktop root, its sole local workspace and the current project
        # descriptor must agree. Single-chat and general grants do not grant Git.
        if self.access.binding != "projects":
            return
        with self.index.db(self.index.source/"conversation_summaries.db") as conn:
            rows = conn.execute("""SELECT project_id, workspace_uris FROM conversation_summaries
                WHERE conversation_id=? AND nesting_depth=0 AND coalesce(source,'')=''
                AND coalesce(killed,0)=0 AND length(workspace_uris)<=65536"""
                + root_filter(conn) + " LIMIT 2", (sid,)).fetchall()
        if len(rows) != 1:
            return
        project, uris = rows[0]
        if not canonical(project) or project not in self.access.scope()[0] or os.path.lexists(self.access.general_record(sid)):
            return
        file = self.access.project_directory()/(project+".json")
        try:
            item = project_descriptor(file)
        except ValueError:
            return
        resources = item["projectResources"]["resources"]
        if not isinstance(resources, list) or len(resources) != 1:
            return
        uri = resources[0]["gitFolder"]["folderUri"]
        if not isinstance(uri, str) or not uri.startswith("file:///"):
            return
        parts = urlsplit(uri)
        path = unquote(parts.path, errors="strict")
        root = Path(path)
        if (parts.query or parts.fragment or parts.netloc or not readable(uri) or not readable(path)
                or path.startswith("//") or str(root) != path or root.resolve(strict=True) != root
                or not root.is_dir() or root in (Path.home(), self.access.root, self.access.root.parent, self.index.source, self.index.source.parent)
                or root in Path.home().parents or self.access.root in root.parents or self.index.source.parent in root.parents):
            return
        st = root.stat()
        binding = dict(session_id=sid, project=project, root=path, identity=f"{st.st_dev}:{st.st_ino}")
        selected_uris = json.loads(uris)
        try:
            linked = linked_workspace(self, sid, item, uri, selected_uris)
        except (ValueError, OSError, TypeError, KeyError, RuntimeError):
            return
        if linked:
            binding.update(linked)
            root = Path(binding["root"])
        elif selected_uris != [uri]:
            return
        if turn is not None:
            selected = []
            for value in paths:
                f = Path(value)
                if root in f.parents and ".." not in f.parts:
                    selected.append(str(f.relative_to(root)))
            if sum(len(name.encode()) for name in selected) > 131072:
                return
            binding.update(turn_id=turn, paths=selected)
        return dict(workspace=binding)

    def artifact_visible(self, sid, body):
        if not canonical(sid) or not isinstance(body.get("path"), str):
            return None
        file = Path(body["path"])
        if self.artifact_metadata(sid, file):
            return {"artifact_visible": True}

    def artifact_metadata(self, sid, file):
        # Both file access and the panel must check the same user-facing
        # record. Never use a detached metadata file or follow a link.
        if (not canonical(sid) or file.parent != self.index.source/"brain"/sid
                or file.resolve() != file or not file.is_file() or file.stat().st_nlink != 1):
            return None
        meta = file.with_name(file.name+".metadata.json")
        if meta.resolve() != meta or not meta.is_file():
            return None
        with open_snapshot(meta) as stream:
            before = os.fstat(stream.fileno())
            if not stat.S_ISREG(before.st_mode) or before.st_nlink != 1 or before.st_size > 65536:
                return None
            raw = stream.read(65537)
            after = meta.lstat()
            if (len(raw) != before.st_size or not os.path.samestat(before, after) or after.st_nlink != 1
                    or before.st_mtime_ns != after.st_mtime_ns or before.st_size != after.st_size):
                return None
            data = json.loads(raw, object_pairs_hook=unique_fields)
        if (isinstance(data, dict) and data.get("userFacing") is True
                and all(data.get(key, sid) == sid for key in ("cascadeId", "conversationId", "rootConversationId", "sessionId"))):
            return data
        return None

    def history_page(self, sid, body, history, private, authorized, metadata):
        images = [] if body.get("include_input_images") is True and canonical(sid) else None
        process = images is not None and body.get("include_process") is True
        page = history(self.index.source, sid, body.get("before", 0), body.get("limit", 0) or 20,
                       self.index.db, images, **({"process": True} if process else {}))
        # A long walk or file replacement must not outlive a scope change.
        if not private() or not authorized(sid, cached=not images):
            raise ValueError()
        if images:
            # A single-session binding alone cannot attest that this ID
            # still resolves to one live, local Desktop root.
            count = metadata(sid)[2]
            if type(count) is not int or count < 0:
                raise ValueError()
            images = [(idx, data) for idx, data in images if idx < count]
            page["entries"] = [e for e in page["entries"]
                               if e.get("process", {}).get("kind") != "view" or e["step"] < count]
            for entry in page["entries"]:
                if not entry["text"] and entry["step"] >= count:
                    entry["text"] = "[Image]"
        return {"page":page, "_input_images":images} if images else {"page":page}

    def model_settings(self, sid, available_catalog, private, authorized, metadata, last_input, native):
        if not canonical(sid):
            return None
        catalog = available_catalog()
        if not catalog or not private() or not authorized(sid):
            return None
        initial = metadata(sid)
        _, status, count, busy = initial

        def lookup():
            with self.index.db(self.index.source / "conversations" / (sid + ".db")) as conn:
                conn.execute("BEGIN")
                # The index and the trajectory can be updated separately. Avoid
                # showing the previous choice while the newer input is missing.
                if conn.execute("SELECT max(idx) FROM steps").fetchone()[0] != count - 1:
                    return None
                return last_input(conn)

        if count == 0 and not busy and status == "CASCADE_RUN_STATUS_IDLE":
            choice = start_selection(catalog, self.index.source)
        elif type(count) is int and count > 0:
            choice = restored_selection(catalog, sid, lookup, native)
        else:
            return None
        if not choice or not private() or not authorized(sid) or metadata(sid) != initial:
            return None
        return {"selection": dict(session_id=sid, writable=False, revision="", **choice)}
