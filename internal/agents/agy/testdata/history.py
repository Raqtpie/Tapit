"""Synthetic AGY history races. Never consult an installed host or user data."""
from concurrent.futures import ThreadPoolExecutor
import io
import json
from pathlib import Path
import sys
import tempfile
import time
from unittest.mock import patch

sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"plugin"))
import catalog as c


def row(i, value="ok", user=False):
    if user:
        value = "<USER_REQUEST>"+value+"</USER_REQUEST><ADDITIONAL_METADATA>PRIVATE</ADDITIONAL_METADATA>"
    return json.dumps(dict(type="USER_INPUT" if user else "PLANNER_RESPONSE",
                           step_index=i,content=value,thinking="PRIVATE")).encode()+b"\n"


def unpack(page):
    return [v["step"] for v in page["entries"]]


with tempfile.TemporaryDirectory() as tmp:
    root, sid = Path(tmp).resolve(), "sample"
    log=root/"brain"/sid/".system_generated/logs/transcript.jsonl"
    log.parent.mkdir(parents=True)

    def get(before=0,limit=20):
        return c.history(root,sid,before,limit)

    assert get()["entries"]==[]
    # Exercise every byte boundary including rows larger than one block.
    fixture=row(0)+row(2,"中文"*500)+row(3,"valid",True)
    for size in (1,2,3,65,128,256,4096,65536):
        with patch.object(c,"_HISTORY_BLOCK",size):
            for data in (fixture,fixture[:-1],b"\n"+fixture,fixture+b"\n"):
                assert list(c._lines_backwards(io.BytesIO(data),len(data)))==list(reversed([v for v in data.split(b"\n") if v]))

    deep = b'{"type":"PLANNER_RESPONSE","step_index":7,"content":'+b'['*1200+b'0'+b']'*1200+b'}\n'
    log.write_bytes(row(0,"first",True)+row(1,"hello") + b'not json\n' + deep +
                    b'{"type":"PLANNER_RESPONSE","step_index":9,"content":"begin \\ud800 end"}\n' +
                    row(2**80,"wrong") + b'{"type":"PLANNER_RESPONSE","step_index":11,"content":"partial')
    head=get()
    assert unpack(head)==[0,1,9] and head["entries"][-1]["text"]=="begin \ufffd end"
    assert "PRIVATE" not in json.dumps(head)
    with log.open("ab") as stream:
        stream.write(b'"}\n')
    assert unpack(get())==[0,1,9,11]
    log.write_bytes(row(0)+row(1,"x"*(c._HISTORY_LINE+100))+row(4))
    assert unpack(get())==[0,4]

    # The JSON frame budget includes HTML and Go's Unicode line separator escapes.
    log.write_bytes(b"".join(row(i,"甲"+("😀<>&\u2028\u2029\n"*3000)+"乙", i%2==0) for i in range(33)))
    before, all_rows = 0, []
    while True:
        page=get(before,50)
        assert page["entries"] and all(v["truncated"] for v in page["entries"])
        assert all(i < before or before==0 for i in unpack(page))
        assert len(json.dumps(page,ensure_ascii=False).encode()) < 100500
        all_rows = unpack(page)+all_rows
        if not page["more"]:
            break
        before=page["entries"][0]["step"]
    assert all_rows==list(range(33))

    # Replace the file between open and validation. The obsolete handle
    # must never supply the response, even for equal-length replacement.
    log.write_bytes(row(1,"first"))
    first=c._visible_page
    calls=[]
    def swap(*args):
        page=first(*args)
        calls.append(1)
        if len(calls)==1:
            temp=log.with_suffix(".tmp")
            temp.write_bytes(row(1,"fresh"))
            temp.replace(log)
        return page
    with patch.object(c,"_visible_page",side_effect=swap):
        assert get()["entries"][0]["text"]=="fresh" and len(calls)==2
    log.write_bytes(row(2,"now"))
    def append(*args):
        page=first(*args)
        with log.open("ab") as stream:
            stream.write(row(3,"later"))
        return page
    with patch.object(c,"_visible_page",side_effect=append):
        assert unpack(get())==[2]
    assert unpack(get())==[2,3]

    tool=json.dumps(dict(type="GENERIC",content="x"*32768)).encode()+b"\n"
    with log.open("wb") as stream:
        stream.write(row(0))
        for _ in range(1536):
            stream.write(tool)
        for i in range(2,23):
            stream.write(row(i,"visible",i%2==0))
    start=time.perf_counter()
    with patch.object(c,"_lines_backwards",wraps=c._lines_backwards) as scans:
        head=get()
        ms=1000*(time.perf_counter()-start)
        assert unpack(head)==list(range(3,23)) and head["more"]
        with ThreadPoolExecutor(6) as pool:
            assert all(x==head for x in pool.map(lambda _:get(),range(100)))
        assert scans.call_count==1
        head["entries"][0]["text"]="changed outside cache"
        assert get()["entries"][0]["text"]=="visible"
    assert unpack(get(3))==[0,2]
    print("PASS malformed rows, Unicode, pagination, live append, rotation, %d bytes, %.3fms initial, 100 warm reads zero scans" %
          (log.stat().st_size,ms))

# AGY's transcript removes the middle of a long assistant message. Use the
# public response of the same step only when each boundary and byte count agree.
import sqlite3
from contextlib import contextmanager
from agy_wire import visible


def packed(blob):
    n = len(blob)
    data = b""
    while n >= 128:
        data += bytes([128 | (n & 127)])
        n >>= 7
    return data + bytes([n]) + blob


def planner(text):
    return b"\xa2\x01" + packed(b"\x0a"+packed(text.encode()) + b"\x12"+packed(b"PRIVATE"))


@contextmanager
def readonly(path):
    database = sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)
    try:
        yield database
    finally:
        database.close()


with tempfile.TemporaryDirectory() as tmp:
    root, sid = Path(tmp).resolve(), "sample"
    log = root/"brain"/sid/"transcript.jsonl"
    log.parent.mkdir(parents=True)
    dbpath = root/"conversations"/"sample.db"
    dbpath.parent.mkdir()
    gap = "中文😀"*4100
    head,tail = "[示例](file:///a", "/demo.go#L13)"
    text = head+gap+tail
    short = head+"\n<truncated %d bytes>\n"%len(gap.encode())+tail

    def shortened(i):
        return json.dumps(dict(type="PLANNER_RESPONSE", step_index=i, content=short,
                               truncated_fields=["content"])).encode()+b"\n"

    log.write_bytes(shortened(1)+shortened(2)+shortened(3))
    def readpage(before=0):
        return c.history(root, sid, before, 20, readonly)

    assert all(x["truncated"] for x in readpage()["entries"])
    database = sqlite3.connect(dbpath)
    database.execute("create table steps (idx integer primary key, step_type, step_payload)")
    database.executemany("insert into steps values (?,?,?)", [
        (1,15,planner(text)), (2,15,planner(text)), (3,15,planner(text))])
    database.commit()
    page = readpage()
    assert unpack(page)==[2,3] and page["more"] and unpack(readpage(2))==[1]
    assert all(e["text"]==text and not e["truncated"] for e in page["entries"])
    for kind, payload in ((14,planner(text)),(15,planner(head+"😀"+tail)),(15,planner("bad"+gap+tail)),
                          (15,planner(text+"bad")),(15,b"broken")):
        database.execute("update steps set step_type=?,step_payload=? where idx=3",(kind,payload))
        database.commit()
        e=readpage()["entries"][-1]
        assert e["truncated"] and e["text"]==short
    database.close()
    print("PASS matched public step recovery, failed reads, Unicode size and restored-page boundaries")
