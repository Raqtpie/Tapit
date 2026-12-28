"""Summarize only the synthetic soak checkpoints. No interaction with running processes."""
from datetime import datetime
import json
from pathlib import Path
import sys


def summarize(folder):
    rows=[]
    with (folder/"checkpoints.jsonl").open("rb") as stream:
        for line in stream:
            if line.endswith(b"\n"):
                rows.append(json.loads(line))
    first, latest=rows[0],rows[-1]
    mode=first.get("mode","long")
    native=first.get("reference_kind")=="host_step"
    expected=({"1800","7200"} if native else {"1800","7200","28800"}) if mode=="long" else {"5","10"}
    assert first["event"]=="armed" and first["host"]=="synthetic" and set(first["cases"])==expected
    stamp=datetime.fromisoformat(first["started_at"])
    previous=stamp
    max_gap=0
    for row in rows:
        assert row["started_at"]==first["started_at"] and set(row["cases"])==expected
        assert row["version"]==first["version"]
        now=datetime.fromisoformat(row["updated_at"])
        assert now>=previous
        max_gap=max(max_gap,(now-previous).total_seconds())
        previous=now
        for seconds,case in row["cases"].items():
            assert case["fingerprint"]==first["cases"][seconds]["fingerprint"]
            assert case["due"]==first["cases"][seconds]["due"]
            assert (datetime.fromisoformat(case["due"])-stamp).total_seconds()==int(seconds)
    cases={}
    for seconds,case in latest["cases"].items():
        summary={k:v for k,v in case.items() if k not in ("fingerprint","hook_pid")}
        if summary["state"]=="passed":
            assert min(case["monotonic_seconds"],case["wall_seconds"])>=int(seconds)
            assert case["decision"]=="deny" and case["duplicate"]=="unavailable"
            assert json.loads((folder/f"result-{seconds}.json").read_bytes())==case
        cases[seconds]=summary
    if latest["event"]=="passed":
        assert all(c["state"]=="passed" for c in cases.values())
        assert json.loads((folder/"final.json").read_bytes())==latest
    return dict(version=latest["version"],mode=mode,host="synthetic",transport="Unix socket",
                event=latest["event"],started_at=first["started_at"],observed_at=latest["updated_at"],
                checkpoints=len(rows),longest_gap_seconds=round(max_gap,3),stable_references=not native, stable_host_step=native,
                restarts=len(latest.get("restarts",[])),host_replay=latest.get("host_replay"),
                pause_seconds=latest.get("pause_seconds"),offline_revocation=latest.get("offline_revocation"),
                cases=cases,source_sha256=json.loads((folder/"source-sha256.json").read_bytes()))


if __name__=="__main__":
    if not __debug__:
        raise SystemExit("Run with assertions enabled")
    print(json.dumps(summarize(Path(sys.argv[1])),indent=2))
