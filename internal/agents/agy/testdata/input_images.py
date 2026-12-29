"""Only synthetic USER_INPUT steps and throwaway SQLite / WAL snapshots."""
import base64
import json
import sqlite3
import sys
import tempfile
from contextlib import contextmanager
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]/"plugin"))
import agy_wire as wire
import catalog


def varint(n):
    return bytes([n]) if n < 128 else bytes([(n & 127) | 128]) + varint(n >> 7)


def pack(key, value):
    if isinstance(value, int):
        return varint(key << 3) + varint(value)
    return varint(key << 3 | 2) + varint(len(value)) + value


def user(chunk, text=b""):
    return pack(19, pack(3, pack(1, text)) + chunk)


def media(data, mime=b"image/png", extra=b""):
    return pack(9, pack(1, mime) + (pack(2, data) if data is not None else b"") + extra)


# Small PNG and GIF already encoded as fixture bytes.
png = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
gif = base64.b64decode("R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==")
origin = pack(3, 4)
secret = b"PRIVATE"
item = dict(text="fixture", step=1, sent_at_ms=1700000000000)


def read(raw, metadata=origin, budget=wire.INPUT_PAGE_LIMIT):
    return wire.input_images(raw, metadata, item, budget)


def rejected(raw, metadata=origin):
    try:
        previews = read(raw, metadata)
    except ValueError:
        return
    assert not any(previews)


payload = user(media(png), b"fixture")
assert read(payload) == [png]
assert read(user(media(png, extra=pack(6, gif)))) == [gif]
assert read(user(media(None, extra=pack(3, pack(1, secret))+pack(6, gif)))) == [gif]
assert read(user(media(None, extra=pack(5, b"file:///PRIVATE")))) == [b""]
assert read(user(pack(5, pack(1, base64.b64encode(gif)) + pack(2, b"image/gif")))) == [gif]
assert read(user(media(gif, b"image/gif")+media(png)), budget=len(gif)) == [gif, b""]
assert read(pack(5, origin) + payload, metadata=None) == [png]
for metadata in (None, pack(3, 2), pack(3, 3), pack(3, 5), pack(3, 6), origin+origin,
                 origin+pack(1, pack(1, 1700000001))):
    rejected(payload, metadata)
for invalid in (payload+payload, payload[:-1], payload+pack(20, b"assistant"),
                pack(5, pack(3, 6))+payload, pack(4, 9)+payload, pack(1, 15)+payload,
                user(media(png), b"other prompt"), user(media(png, b"application/pdf")),
                user(media(png, b"image/jpeg")), user(media(png, extra=pack(3, secret))),
                user(media(png, extra=pack(2, png))), user(pack(4, media(png))),
                user(pack(5, pack(1, b"bad://base64")+pack(2, b"image/png"))),
                user(media(secret)), user(media(None, extra=pack(18, png)))):
    rejected(invalid)
print("PASS native media and legacy base64, thumbnail preference, SDK/model/implicit inputs, wrong steps and ambiguous fields")


@contextmanager
def readonly(path):
    db = sqlite3.connect(path.as_uri()+"?mode=ro", uri=True)
    try:
        yield db
    finally:
        db.close()


with tempfile.TemporaryDirectory() as temp:
    root = Path(temp).resolve()
    sid = "fixture"
    log = root/"brain"/sid/"transcript.jsonl"
    dbpath = root/"conversations"/"fixture.db"
    log.parent.mkdir(parents=True)
    dbpath.parent.mkdir()
    sql = sqlite3.connect(dbpath, isolation_level=None)
    sql.execute("PRAGMA journal_mode=WAL")
    sql.execute("CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type, status, step_payload, metadata)")

    def add(idx, body, text="", status=3, source="USER_EXPLICIT", step_type=14):
        row = dict(step_index=idx, type="USER_INPUT", source=source,
                   content="<USER_REQUEST>"+text+"</USER_REQUEST><ADDITIONAL_METADATA>PRIVATE")
        with log.open("a") as out:
            print(json.dumps(row), file=out)
        sql.execute("INSERT INTO steps VALUES(?,?,?,?,?)", (idx,step_type,status,body,origin))

    def page(limit=20, before=0, database=readonly):
        images = []
        p = catalog.history(root, sid, before, limit, database, images)
        assert "PRIVATE" not in json.dumps(p) and "_skip_images" not in json.dumps(p)
        return [(entry["step"], entry["text"]) for entry in p["entries"]], images

    add(0, user(b"", b"plain"), "plain")
    assert page() == ([(0, "plain")], [])
    def no_sql(path):
        raise AssertionError("unchanged text page opened SQLite")
    for _ in range(100):
        assert page(database=no_sql) == ([(0, "plain")], [])
    sql.execute("UPDATE steps SET step_payload=? WHERE idx=0", (user(media(png), b"plain"),))
    assert page() == ([(0, "plain")], [(0,png)])
    add(1, user(media(gif, b"image/gif")))
    add(2, user(media(None, extra=pack(5, b"file:///PRIVATE"))))
    add(3, user(media(png)), source="SYSTEM_SDK")
    add(4, user(media(png)), status=9)
    add(5, user(media(png)), step_type=15)
    add(6, user(b""), "do not fetch file:///fixture.png")
    rows, images = page()
    assert rows == [(0,"plain"), (1,""), (2,"[Image]"), (6,"do not fetch file:///fixture.png")]
    assert images == [(0,png), (1,gif)]
    assert page(1,2) == ([(1,"")], [(1,gif)])
    assert page(1,1) == ([(0,"plain")], [(0,png)])
    assert page(1,6) == ([(2,"[Image]")], [])
    assert all("text" in row and row["text"] for row in catalog.history(root, sid, database=readonly)["entries"])
    # Latest previews win. The per-item and per-page limits apply independently.
    with patch.object(catalog, "INPUT_PAGE_LIMIT", len(gif)):
        assert page()[1] == [(1,gif)]
    huge = png.ljust(wire.INPUT_IMAGE_LIMIT, b"x")
    add(7, user(media(huge)))
    add(8, user(media(huge)))
    add(9, user(media(huge+b"x")))
    rows, images = page()
    assert rows[-3:] == [(7, ""), (8, ""), (9, "[Image]")]
    assert [step for step,_ in images] == [7,8]
    assert sum(len(data) for _,data in images) == wire.INPUT_PAGE_LIMIT
    # Screenshot results can be native capture, image views or the current
    # webview_browser generic result. No URI, arguments or text are opened.
    raw = pack(1, b"image/png") + pack(2, png) + pack(6, gif)
    created = pack(1, pack(1, 1700000000) + pack(2, 234000000))
    def tool(idx, name, kind, arm, data):
        with log.open("a") as out:
            print(json.dumps(dict(step_index=idx, type=name, status="DONE",
                                  created_at="2023-11-14T22:13:20Z", content="PRIVATE")), file=out)
        sql.execute("INSERT INTO steps VALUES(?,?,?,?,?)", (idx, kind, 3, pack(arm, data), created))
    with log.open("a") as out:
        print(json.dumps(dict(step_index=10, type="PLANNER_RESPONSE", content="Checking",
                              tool_calls=[{"name":"webview_browser"}])), file=out)
    tool(11, "GENERIC", 132, 140, pack(2, pack(4, raw)))
    tool(12, "VIEW_FILE", 8, 14, pack(15, raw))
    tool(13, "CAPTURE_BROWSER_SCREENSHOT", 63, 75, pack(11, raw))
    tool(14, "CAPTURE_BROWSER_SCREENSHOT", 63, 75, pack(2, 1)+pack(11, raw))
    with log.open("a") as out:
        print(json.dumps(dict(step_index=15, type="PLANNER_RESPONSE", content="Done")), file=out)
    pictures = []
    result = catalog.history(root, sid, 0, 5, readonly, pictures, True)
    assert [e["process"]["kind"] for e in result["entries"]] == ["note","view","view","view","answer"]
    assert pictures == [(11,png),(12,png),(13,png)]
    assert "PRIVATE" not in json.dumps(result) and "_view" not in json.dumps(result)
    assert not any("process" in e for e in catalog.history(root,sid)["entries"])
    assert wire.viewed_images(pack(14, pack(15, raw)), created, dict(_view=8,sent_at_ms=1700000000001), 1024) == []
    sql.close()
    dbpath.rename(root/"other.db")
    dbpath.symlink_to(root/"other.db")
    assert not page(database=no_sql)[1]
    print("PASS empty messages, page boundaries, WAL invalidation, 100 unchanged polls without SQL, 16/32 MiB and symlink rejection")
