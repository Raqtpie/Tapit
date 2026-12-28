"""One minute of read-only sampling on one explicitly selected Desktop chat.

Run while the selected chat is producing a long plain-text answer. A current
Link is required. This utility cannot submit a message, install a plugin, read
an engine credential, or request or save the text of an answer.
"""
import argparse
import json
from pathlib import Path
import statistics
import sys
import time
import uuid

sys.path.insert(0, str(Path(__file__).resolve().parents[2]/"plugin"))
from link_platform import connect_local


def sample(path, sid):
    if str(uuid.UUID(sid)) != sid:
        raise ValueError()
    with connect_local(path, 6) as peer:
        peer.sendall(json.dumps(dict(op="diagnostic.sample", body=dict(session_id=sid))).encode()+b"\n")
        with peer.makefile("rb") as stream:
            reply = json.loads(stream.readline(4096))
    if reply.get("ok") is not True:
        raise ValueError()
    return reply["data"]


def probe(path, sid, seconds=60, interval=.05):
    start = time.monotonic()
    errors = 0
    samples = []
    active = False
    while time.monotonic() - start < seconds:
        tick = time.monotonic()
        try:
            info = sample(path, sid)
        except (OSError, ValueError, KeyError):
            errors += 1
        else:
            if info.get("state") == "running":
                active = True
            if info.get("step", -1) >= 0:
                samples.append((round(1000*(tick-start)), info))
                if active and info.get("state") in ("completed", "failed", "cancelled"):
                    break
        time.sleep(max(0, tick + interval - time.monotonic()))
    return summarize(samples, errors)


def summarize(samples, errors):
    results = dict(samples=len(samples), errors=errors)
    if not samples:
        return results
    last = samples[-1][1]
    same = [(ms, d) for ms, d in samples if (d["turn"], d["step"]) == (last["turn"], last["step"])]
    results.update(terminal=last["state"] != "running", same_step=len(same),
                   limit_field=any(d.get("limit_field") for _, d in same))
    times = [d["rpc_us"] for _, d in same if "rpc_us" in d]
    if times:
        results["median_rpc_us"] = statistics.median(times)
    sqlite = [(ms, d["sqlite_chars"]) for ms, d in same]
    results["sqlite"] = growth(sqlite)
    results["ls"] = {}
    for name in ("response", "modifiedResponse", "content", "text", "originalResponse", "responseText"):
        replies = [(ms, d["lengths"][name], d["sqlite_chars"]) for ms, d in same if name in d.get("lengths", {})]
        if not replies:
            continue
        aligned = [(ms, v["chars"]) for ms, v, _ in replies if v["aligned"]]
        results["ls"][name] = dict(growth(aligned), mismatch=len(replies)-len(aligned),
                                   ahead=sum(v["chars"] > n for _, v, n in replies),
                                   behind=sum(v["chars"] < n for _, v, n in replies))
    return results


def growth(rows):
    points, latest = [], 0
    for stamp, n in rows:
        if n > latest:
            points.append(stamp)
        latest = n
    result = dict(updates=len(points), final_chars=latest)
    if points:
        result["first_ms"] = points[0]
    if len(points) > 1:
        delta = [b-a for a, b in zip(points, points[1:])]
        result.update(median_ms=statistics.median(delta), longest_ms=max(delta))
    return result


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("session_id")
    cli.add_argument("--home", type=Path, default=Path.home()/".tapit")
    args = cli.parse_args()
    print(json.dumps(probe(args.home/"agy"/"bridge.sock", args.session_id), indent=2))
