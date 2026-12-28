"""Read the model AGY restores for a conversation, without reading assistant text."""
import os
import re
import stat
import uuid
from agy_wire import MAX_SIZE, field


def _desktop_state(path):
    # AGY owns this file (normally 0644), not Tapit's private state. Bound
    # the read and verify file identity, without requiring POSIX owner bits.
    before = path.lstat()
    if not stat.S_ISREG(before.st_mode) or before.st_nlink != 1 or before.st_size > 65536:
        raise ValueError()
    with path.open("rb") as src:
        if not os.path.samestat(before, os.fstat(src.fileno())):
            raise ValueError()
        data = src.read(65537)
    after = path.lstat()
    if (len(data) != before.st_size or not os.path.samestat(before, after)
            or after.st_mtime_ns != before.st_mtime_ns or after.st_nlink != 1):
        raise ValueError()
    return data


def start_selection(catalog, source):
    """Only an empty composer can inherit the desktop-wide last selection."""
    try:
        state = _desktop_state(source / "antigravity_state.pbtxt")
    except FileNotFoundError:
        state = b""
    except (OSError, ValueError):
        return None
    lines = [line for line in state.splitlines() if re.match(rb"^last_selected_agent_model\b", line)]
    if not lines:
        return catalog.selection(catalog.preferred)
    if len(lines) != 1:
        return None
    match = re.fullmatch(rb"last_selected_agent_model\s*:\s*(MODEL_[A-Z0-9_]{1,150})\s*", lines[0])
    return catalog.selection(match[1].decode("ascii")) if match else None


def turn_input(conn):
    """Return the explicit user step for this execution, plus its verified ID.

    Desktop 2.43.1 records an invocation-hook userMessage as a USER_INPUT
    from SYSTEM_SDK (source 6). Its StepMetadata execution UUID (field 12)
    stays identical to the original USER_EXPLICIT (4) step. An unrelated
    or unverified SDK input must never inherit the previous turn.
    """
    if not any(c[1] == "metadata" for c in conn.execute("PRAGMA table_info(steps)")):
        return conn.execute("SELECT max(idx) FROM steps WHERE step_type=14").fetchone()[0], None
    latest = execution = None
    for idx, meta in conn.execute("""SELECT idx,CASE WHEN length(metadata)<=65536 THEN metadata END
            FROM steps WHERE step_type=14 ORDER BY idx DESC"""):
        if latest is None:
            latest = idx
        try:
            source = field(meta, 3, 0)
            key = field(meta, 12, 2).decode("ascii")
            if str(uuid.UUID(key)) != key or execution and key != execution:
                break
        except (ValueError, TypeError, AttributeError):
            break
        if source == 4:
            return idx, key
        if source != 6:
            break
        execution = key
    return latest, None


def last_input(conn):
    # Read just one submitted USER_INPUT. A missing or ambiguous plan on the
    # newest input is unknown; never walk back into a previous turn.
    idx, _ = turn_input(conn)
    row = conn.execute("""
        SELECT idx, CASE WHEN length(step_payload)<=? THEN step_payload END
        FROM steps WHERE step_type=14 AND idx=? LIMIT 1
    """, (MAX_SIZE, idx)).fetchone()
    if not row or type(row[0]) is not int or row[0] < 0:
        return None
    payload = row[1]
    # Step.userInput -> userConfig -> plannerConfig -> planModel.
    for tag in (19, 12, 1):
        if not payload:
            return None
        payload = field(payload, tag, 2)
    model = field(payload, 1, 0) if payload else None
    return (row[0], model) if model else None


def restored_selection(catalog, sid, lookup, native):
    submitted = lookup()
    if not submitted:
        return None
    idx, number = submitted
    # AGY 2.43.1 defines MODEL_PLACEHOLDER_M0..M1650 at 1000..2650.
    # Resolve the name against the live catalog, never a fixed model list.
    if 1000 <= number <= 2650:
        return catalog.selection("MODEL_PLACEHOLDER_M" + str(number - 1000))
    # A named enum outside the verified range must come from the same native
    # user step. Do not inspect generated model metadata or use a global ID.
    result = native("GetCascadeTrajectorySteps", {
        "cascadeId": sid, "stepOffset": idx, "disableRehydration": True,
    })
    try:
        enum = result["steps"][0]["userInput"]["userConfig"]["plannerConfig"]["planModel"]
    except (KeyError, TypeError, IndexError):
        return None
    if isinstance(enum, str) and lookup() == submitted:
        return catalog.selection(enum)
