"""Explicit project membership and the Link's per-operation delegation policy."""
from dataclasses import dataclass
import json
import os
from pathlib import Path
import stat
from typing import Callable
import uuid

from bridge_ipc import readable, unique_fields
from link_platform import open_snapshot, private_data
from native_command import CommandScope
from native_directory import DirectoryScope, literal_root, scope_for_path
from presets import CHANGES

GENERAL = "@general"  # session.GeneralProject, never sent to AGY
OUTSIDE = "outside-of-project"  # Desktop-managed conversations without a project


def atomic(path, obj, exclusive=False):
    tmp = path.with_name("." + uuid.uuid4().hex)
    try:
        with tmp.open("x") as f:
            json.dump(obj, f)
        if exclusive:
            os.link(tmp, path)
        else:
            tmp.replace(path)
    finally:
        tmp.unlink(missing_ok=True)


def canonical(v):
    try:return str(uuid.UUID(v))==v
    except (TypeError,ValueError,AttributeError):return False


def project_descriptor(file):
    st = file.lstat()
    if (not stat.S_ISREG(st.st_mode) or st.st_nlink != 1 or st.st_size > 1048576
            or file.resolve(strict=True) != file):
        raise ValueError()
    with open_snapshot(file) as src:
        if not os.path.samestat(st, os.fstat(src.fileno())):
            raise ValueError()
        item = json.loads(src.read(1048577), object_pairs_hook=unique_fields)
    if (not isinstance(item,dict) or item.get("id") != file.stem or item.get("archived", False) is not False
            or item.get("sidecar") is not None):
        raise ValueError()
    return item


@dataclass(frozen=True)
class SessionAccess:
    """Keep installation inputs, never a cached copy of mutable grants."""
    root: Path
    binding: str
    write_root: str
    native_stop: bool
    project_directory: Callable

    def desktop_projects(self, create):
        # Read only local project descriptors. Never forward their resources.
        directory = self.project_directory()
        if not directory.exists():
            return []
        result = []
        for file in directory.glob("*.json"):
            if not canonical(file.stem):
                continue
            try:
                name = project_descriptor(file).get("name")
            except (OSError, ValueError, RuntimeError):
                continue
            if isinstance(name, str) and name.strip():
                result.append(dict(id=file.stem, name=name, can_create=create))
        return sorted(result, key=lambda p: (p["name"], p["id"]))

    def scope(self):
        projects, redact, _, _ = self.catalog_scope()
        return projects, redact

    def catalog_scope(self):
        """Read the live catalog and its grants together, even when empty."""
        cfg = json.loads(private_data(self.root/"scope.json", 1 << 20),
                         object_pairs_hook=unique_fields) if (self.root/"scope.json").is_file() else {}
        projects={}
        discover = self.binding == "projects" and cfg.get("discover_projects") is True
        discover_create = discover and cfg.get("discover_create") is True
        if self.binding=="projects":
            # A named project can never opt in implicitly.
            general=cfg.get("general")
            if isinstance(general,dict) and general.get("id")==GENERAL:
                projects[GENERAL]=dict(id=GENERAL,name="普通对话",can_create=general.get("can_create") is True)
            if discover:
                if cfg.get("projects"):
                    raise ValueError()
                projects.update((p["id"], p) for p in self.desktop_projects(discover_create))
            else:
                projects.update({p["id"]:p for p in cfg.get("projects") or [] if canonical(p.get("id"))})
        return projects, bool(cfg.get("redact")), discover, discover_create

    def general_record(self, sid):
        return self.root/("general-"+sid)

    def owner_id(self):
        try:
            owner=private_data(self.root/"owner").decode()
            return owner if canonical(owner) else None
        except (OSError,ValueError):
            return None

    def registered(self, sid,owner):
        if not owner or not canonical(sid):return False
        try:
            record=json.loads(private_data(self.general_record(sid)))
            return record==dict(id=sid,project=GENERAL,owner=owner)
        except (ValueError,OSError):
            return False

    def delegation(self):
        try:
            config = json.loads(private_data(self.root/"scope.json", 1 << 20), object_pairs_hook=unique_fields)
            if isinstance(config, dict):
                return config
        except (OSError, ValueError):
            pass
        return {}

    def delegated_root(self, kind, scope=None):
        scope = self.delegation() if scope is None else scope
        path = scope.get(kind+"_root")
        if (not isinstance(path, str) or not path.startswith("/") or path.startswith("//") or path == "/"
                or not readable(path) or len(path.encode()) > 4096):
            return None
        root = Path(path)
        if (str(root) != path or any(p != p.strip() or p == ".." for p in root.parts)
                or kind == "edit" and any(p.startswith(".") for p in root.parts)
                or root in (self.root, self.root.parent, Path.home(), Path.home()/".gemini")):
            return None
        try:
            st = root.lstat()
            if (not stat.S_ISDIR(st.st_mode) or root.resolve(strict=True) != root
                    or scope.get(kind+"_identity") != f"{st.st_dev}:{st.st_ino}"):
                return None
        except (OSError, RuntimeError):
            return None
        return root

    def command_root(self):
        return self.delegated_root("command")

    def native_command_scope(self):
        config = self.delegation()
        if config.get("native_command") is not True:
            return
        root = self.delegated_root("command", config)
        owner = self.owner_id()
        if root and owner:
            return CommandScope(root, config["command_identity"], owner, self.root,
                                session=config.get("session_approvals") is True,
                                outside=config.get("outside_sandbox") is True)

    def edit_root(self):
        return self.delegated_root("edit")

    def directory_scope(self):
        return self._directory_scope("session_write", "session_read")

    def read_scope(self):
        return self._directory_scope("session_read", "session_write")

    def _directory_scope(self, kind, other_kind):
        config = self.delegation()
        root = self.delegated_root(kind, config)
        if not root or not literal_root(root):
            return
        for other in (self.write_root, config.get("edit_root"), config.get(other_kind+"_root"), self.root.parent):
            if other:
                if not isinstance(other, (Path,str)):
                    return
                other = Path(other)
                if root == other or root in other.parents or other in root.parents:
                    return
        owner = self.owner_id()
        if owner:
            return DirectoryScope(root, config[kind+"_identity"], owner, self.root,
                                  persistent_read=kind=="session_read" and config.get("persistent_read") is True)

    def dynamic_directory_enabled(self, read):
        cfg = self.delegation()
        pin = "session_read_root" if read else "session_write_root"
        return cfg.get("dynamic_directories") is True and not cfg.get(pin)

    def dynamic_directory(self, path, read):
        if not self.dynamic_directory_enabled(read):
            return
        if not read and self.write_root and isinstance(path,str) and Path(path).parent == Path(self.write_root):
            return
        return scope_for_path(None, path, self.owner_id(), self.root)

    def tree_enabled(self):
        return self.native_stop and self.delegation().get("stop_all") is True

    def delegated_modes(self):
        config = self.delegation()
        if config.get("permission_switch") is True:
            modes = config.get("permission_modes")
            if isinstance(modes, list) and all(isinstance(m, str) and m in CHANGES for m in modes):
                return tuple(dict.fromkeys(modes))
        return ()

    def capabilities(self, version, supports_annotations):
        projects, _, discover, discover_create = self.catalog_scope()
        annotations = supports_annotations()
        # Capabilities are negotiated when the connection opens. Requiring
        # an existing row here strands the first project until reconnection.
        # Per-project membership and create grants are still checked on use.
        create = discover_create or any(p.get("can_create") is True for p in projects.values())
        directory = self.directory_scope()
        read = self.read_scope()
        command = self.native_command_scope()
        return dict(id=self.binding,version=version,project_count=sum(canonical(p) for p in projects),
                    stop=self.native_stop,write=bool(self.write_root),questions=True,read_commands=annotations,
                    read_steps=True,read_context=True,guide_hooks=True,steer_bound=True,read_changes=discover or any(canonical(p) for p in projects),
                    read_panel=True,
                    dynamic_read=self.dynamic_directory_enabled(True), dynamic_write=self.dynamic_directory_enabled(False),
                    session_write_root=str(directory.root) if directory else "",
                    session_read_root=str(read.root) if read else "",
                    persistent_read=bool(read and read.persistent_read),
                    commands=bool(command),native_command=bool(command),
                    command_project=command.root.name if command else "",
                    session_approvals=bool(command and command.session),
                    outside_sandbox=bool(command and command.outside),
                    edit=bool(self.edit_root()),stop_all=self.tree_enabled(),hook_pending=False,
                    read_presets=True,preset_origin=True,switch_presets=bool(self.delegated_modes()),read_models=True,
                    read_worktree=discover_create or any(canonical(k) and v.get("can_create") is True for k, v in projects.items()),
                    create=create, start_presets=create and annotations and bool(self.delegated_modes()),
                    archive=annotations, delete=annotations, rename=annotations)
