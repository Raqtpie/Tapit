"""Read-only snapshots of the Desktop index and per-session trajectories."""
import contextlib
from dataclasses import dataclass
import os
from pathlib import Path
import re
import sqlite3
import time
from typing import Callable

from agy_wire import MAX_SIZE, field, visible
from session_access import GENERAL, OUTSIDE, canonical
from session_model import turn_input


def sealed_snapshot(p):
    # After checkpointing a WAL database AGY sometimes removes both side
    # files. Never create them or ignore a live WAL. Guard both ends of the
    # short read, including replacement of the database while it is open.
    if (p.is_symlink() or not p.is_file()
            or any(os.path.lexists(str(p)+suffix) for suffix in ("-wal", "-shm", "-journal"))):
        return None
    st = p.stat()
    return st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns


def sqlite_busy(exc):
    # sqlite_errorcode is unavailable in the system Python 3.9.
    code = getattr(exc, "sqlite_errorcode", None)
    if isinstance(code, int):
        return code & 255 in (5, 6)  # SQLITE_BUSY, SQLITE_LOCKED (incl. extended codes)
    return isinstance(exc, sqlite3.OperationalError) and bool(
        re.search(r"\b(?:locked|busy)\b", str(exc), re.I))


def retry_read(fn, *args):
    """Only replay read-only snapshots. Never retry a submission or decision."""
    for delay in (.04, .08, None):
        try:
            return fn(*args)
        except sqlite3.Error as exc:
            if delay is None or not sqlite_busy(exc):
                raise
            time.sleep(delay)


@contextlib.contextmanager
def db(p):
    if not p.is_file() or p.is_symlink():
        raise ValueError()
    snapshot = None
    for attempt in range(4):
        conn = None
        try:
            conn = sqlite3.connect(p.as_uri()+"?mode=ro",uri=True,timeout=.3,isolation_level=None)
            conn.execute("SELECT 1 FROM sqlite_schema LIMIT 1").fetchone()
            break
        except sqlite3.OperationalError as exc:
            if conn is not None:conn.close()
            # An exclusive writer may not have a journal yet. Never open a
            # locked database as immutable to get around the writer.
            if sqlite_busy(exc):
                raise
            snapshot = sealed_snapshot(p)
            if snapshot is not None and attempt >= 1:
                conn = sqlite3.connect(p.as_uri()+"?mode=ro&immutable=1", uri=True,
                                       timeout=.3, isolation_level=None)
                break
            snapshot = None
            if attempt == 3:
                raise
            time.sleep(.08)
    try:
        conn.execute("PRAGMA query_only = ON")
        yield conn
        if snapshot is not None and sealed_snapshot(p) != snapshot:
            raise sqlite3.OperationalError("AGY changed during the snapshot")
    finally:
        conn.close()


def indexed_project(conn):
    """Use the same Desktop membership for list, history and live actions."""
    # Desktop also records general chats with an empty project AND no
    # workspace. A missing project on a workspace-backed row isn't general.
    if not any(row[1] == "workspace_uris" for row in conn.execute("PRAGMA table_info(conversation_summaries)")):
        return "project_id"
    return ("CASE WHEN coalesce(project_id,'')='' AND trim(coalesce(workspace_uris,'')) IN ('','[]') "
            "THEN '"+OUTSIDE+"' ELSE project_id END")


def root_filter(conn):
    # Some old indexes lack the redundant parent column. If present it must
    # corroborate nesting_depth, including during index recovery.
    if any(row[1] == "parent_conversation_id" for row in conn.execute("PRAGMA table_info(conversation_summaries)")):
        return " AND coalesce(parent_conversation_id,'')=''"
    return ""


def annotation_index(conn):
    columns = {r[1] for r in conn.execute("PRAGMA table_info(conversation_summaries)")}
    return {"conversation_id", "project_id", "raw_summary", "last_modified_time",
            "step_count", "status", "not_fully_idle", "source", "nesting_depth", "killed"} <= columns


@dataclass(frozen=True)
class SessionIndex:
    source: Path
    db: Callable = db

    @contextlib.contextmanager
    def catalog(self, allow_empty):
        """A fresh Desktop profile can create projects before its first chat."""
        path = self.source / "conversation_summaries.db"
        if allow_empty:
            try:
                path.lstat()
            except FileNotFoundError:
                if any(os.path.lexists(str(path) + suffix) for suffix in ("-wal", "-shm", "-journal")):
                    raise
                yield None
                return
        with self.db(path) as conn:
            # Keep locked, corrupt, symlinked or incompatible indexes as errors.
            if allow_empty and not conn.execute("SELECT 1 FROM sqlite_schema LIMIT 1").fetchone():
                yield None
            else:
                yield conn

    def metadata(self, sid):
        with self.db(self.source / "conversation_summaries.db") as conn:
            rows = conn.execute("SELECT "+indexed_project(conn)+""",status,step_count,not_fully_idle
                FROM conversation_summaries WHERE conversation_id=? AND nesting_depth=0
                AND coalesce(source,'')='' AND coalesce(killed,0)=0"""+root_filter(conn)+" LIMIT 2", (sid,)).fetchall()
        if len(rows)!=1:
            raise ValueError()
        return rows[0]

    def current(self, sid, metadata):
        _, status, count, busy = metadata(sid)
        trace = self.source / "conversations" / (sid + ".db")
        if count == 0 and not busy and status == "CASCADE_RUN_STATUS_IDLE":
            # A brand new session may have no database yet. A reset index with
            # existing steps is not a new session, even briefly during recovery.
            if os.path.lexists(trace):
                with self.db(trace) as conn:
                    if conn.execute("SELECT 1 FROM steps LIMIT 1").fetchone():
                        raise ValueError()
            return "idle", "completed", -1, ""
        with self.db(trace) as conn:
            conn.execute("BEGIN")
            turn, _ = turn_input(conn)
            if turn is None:
                raise ValueError()
            last = conn.execute("SELECT idx, step_type, status FROM steps ORDER BY idx DESC LIMIT 1").fetchone()
            answer = conn.execute("""SELECT idx,status,CASE WHEN length(step_payload)<=? THEN step_payload END
                FROM steps WHERE idx>? AND step_type=15 ORDER BY idx DESC LIMIT 1""", (MAX_SIZE,turn)).fetchone()
        idle = not busy and status == "CASCADE_RUN_STATUS_IDLE" and count == last[0]+1
        state = "running"
        if idle:
            # The index and trajectory are separate snapshots. A WAITING tail
            # contradicts IDLE, including when an earlier answer was cancelled.
            # Invalidate cached cards but keep the hook binding for a fresh read.
            if last[2] == 9:
                raise ValueError()
            if last[2] == 6:
                state = "cancelled"
            elif last[1] == 17:
                state = "failed"
            elif answer and answer[1] == 6:
                state = "cancelled"
            else:
                state = "completed"
        else:
            # An in-flight write to the summaries index is not proof of cancellation.
            if status == "CASCADE_RUN_STATUS_IDLE" and not busy:
                raise ValueError()
        return str(turn), state, (answer[0] if answer else -1), (visible(answer[2]) if answer else "")

    def fresh_session(self, sid, project, result):
        # CortexTrajectoryMetadata identifies roots via rootConversationId.
        # Zero-valued protobuf fields can be omitted but conflicting anchors,
        # child conversations and a first turn already started elsewhere cannot.
        meta = result.get("metadata") if isinstance(result, dict) else None
        if (not isinstance(meta, dict) or type(result.get("numSteps", 0)) is not int
                or result.get("numSteps", 0) != 0 or meta.get("parentConversationId") not in (None, "")
                or type(meta.get("nestingDepth", 0)) is not int or meta.get("nestingDepth", 0) != 0):
            return False
        keys=[key for key in ("rootConversationId","conversationId","cascadeId","id") if key in meta]
        if any(meta[key]!=sid for key in keys):
            return False
        if project == GENERAL:
            if (meta.get("projectId") not in (None,"",OUTSIDE) or meta.get("projectEnvConfig")
                    or not keys and meta.get("projectId") not in ("",OUTSIDE)):
                return False
        elif meta.get("projectId") != project:
            return False
        # Confirm a unique, empty desktop root before submitting any text. Allow
        # briefly for the index to catch up, without repeating StartCascade.
        for attempt in range(6):
            with self.db(self.source/"conversation_summaries.db") as conn:
                rows=conn.execute("""SELECT project_id,source,nesting_depth,killed,step_count
                    FROM conversation_summaries WHERE conversation_id=?"""+root_filter(conn)+" LIMIT 2",(sid,)).fetchall()
            if rows:
                found,source,depth,killed,count=rows[0]
                matches = found in (None, "", OUTSIDE) if project == GENERAL else found == project
                return (len(rows)==1 and matches and source in (None,"") and depth==0
                        and killed in (None,0) and count==0)
            if attempt<5:time.sleep(.08)
        return False

    def supports_annotations(self, owner_id):
        if not owner_id():
            return False
        try:
            with self.db(self.source/"conversation_summaries.db") as conn:
                return annotation_index(conn)
        except (OSError, ValueError, sqlite3.Error):
            return False

    def title_matches(self, sid, title):
        # Verify the same title the sidebar reads, without writing to the index.
        with self.db(self.source/"conversation_summaries.db") as conn:
            rows = conn.execute("SELECT title FROM conversation_summaries WHERE conversation_id=? LIMIT 2",
                                (sid,)).fetchall()
        return rows == [(title,)]

    def root_row(self, sid):
        # Read only the named target. Ambiguous IDs are rejected even when the
        # other row would be excluded by the catalog filter.
        with self.db(self.source/"conversation_summaries.db") as conn:
            rows = conn.execute("SELECT "+indexed_project(conn)+""",status,step_count,not_fully_idle,
                last_modified_time,CASE WHEN length(raw_summary)<=1048576 THEN raw_summary END,
                nesting_depth=0 AND coalesce(source,'')='' AND coalesce(killed,0)=0"""
                + root_filter(conn) + " FROM conversation_summaries WHERE conversation_id=? LIMIT 2",
                (sid,)).fetchall()
        if not rows:
            return None
        (pid, status, count, busy, modified, raw, root), = rows
        if pid == GENERAL or not root or status != "CASCADE_RUN_STATUS_IDLE" or busy != 0:
            raise ValueError()
        return GENERAL if pid == OUTSIDE else pid, count, modified, raw

    def prior_input(self, sid, base, turn):
        # No private text or timestamps. A second user input proves the first
        # post-submission turn has ended, even if the phone missed its idle read.
        with self.db(self.source / "conversations" / (sid+".db")) as conn:
            return conn.execute("""SELECT 1 FROM steps WHERE step_type=14
                AND idx>? AND idx<? LIMIT 1""", (base, turn)).fetchone() is not None

    def pending_summary(self, sid, private, authorized):
        if not private() or not canonical(sid) or not authorized(sid):
            return
        with self.db(self.source / "conversation_summaries.db") as conn:
            rows = conn.execute("""
                SELECT raw_summary FROM conversation_summaries WHERE conversation_id=?
                AND nesting_depth=0 AND coalesce(source,'')='' AND coalesce(killed,0)=0
                AND status='CASCADE_RUN_STATUS_RUNNING' AND length(raw_summary)<=1048576 LIMIT 2
            """, (sid,)).fetchall()
        if len(rows) == 1:
            return rows[0][0]

    def preset_row(self, sid, private, authorized):
        if not private() or not authorized(sid):
            raise ValueError()
        with self.db(self.source / "conversation_summaries.db") as conn:
            row, = conn.execute("""
                SELECT project_id, status, step_count, not_fully_idle, last_modified_time, raw_summary
                FROM conversation_summaries WHERE conversation_id=? AND nesting_depth=0
                AND coalesce(source,'')='' AND coalesce(killed,0)=0 AND length(raw_summary)<=1048576 LIMIT 2
            """, (sid,)).fetchall()
        return row

    def read_cached(self, fn, sid, read_cache, current, pending_summary):
        # Only read-only polling can hit this cache. Preserve both native
        # revalidations on pending interactions. Never cache approval material.
        paths = [self.source/"conversation_summaries.db"]
        if fn in (current, pending_summary):
            paths.append(self.source/"conversations"/(sid+".db"))

        def keep(value):
            if fn is pending_summary:
                return value is None
            return fn is not current or len(value[3]) <= 262144

        def fetch():
            value = retry_read(fn, sid)
            if fn is pending_summary and value and not field(value, 8):
                return None
            return value

        return read_cache.read(paths, (self.source, fn, sid), fetch, keep)
