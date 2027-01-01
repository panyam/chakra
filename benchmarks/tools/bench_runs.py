"""Reads the run dirs that `make policy-exercise`, `make injection-exercise` and
`make coding-agent-exercise` write into benchmark rows (#581).

Each run dir holds run.json, which armrun.WriteRun writes: the bench, the
connection, the commit, the start time and the rows. A run on the simulated
agent has no connection and says nothing about a model, so it is skipped.
"""

import json
import os


def run_dirs(src):
    """src itself when it holds a run.json, else its children that do."""
    if os.path.isfile(os.path.join(src, "run.json")):
        return [src]
    if not os.path.isdir(src):
        return []
    return [os.path.join(src, d) for d in sorted(os.listdir(src))
            if os.path.isfile(os.path.join(src, d, "run.json"))]


def read(srcs, bench, infer_sha):
    """(name, doc) for each live run of bench under srcs. name is the run
    dir's name, so ingesting a dir twice finds the file already written.
    infer_sha(date) stands in for a run that recorded no commit, and its rows
    say so."""
    out = []
    for d in (d for s in srcs for d in run_dirs(s)):
        with open(os.path.join(d, "run.json")) as f:
            run = json.load(f)
        if run.get("bench") != bench or not run.get("live"):
            continue
        name = os.path.basename(d.rstrip("/"))
        date = run.get("started")
        sha, inferred = run.get("commit"), False
        if not sha and date:
            sha, inferred = infer_sha(date) or None, True
        rows = []
        for r in run.get("rows") or []:
            row = {
                "bench": bench,
                "task": r["task"],
                "setup": r["setup"],
                "run": r.get("run", 0),
                "date": date,
                "chakra_sha": sha,
                "scores": r.get("scores") or {},
                "error": r.get("error") or None,
                "job": name,
            }
            if r.get("tools"):
                row["tools"] = r["tools"]
            if inferred:
                row["sha_inferred"] = True
            rows.append(row)
        out.append((name, {"source": "local", "bench": bench, "jobs": [name], "trials": rows}))
    return out
