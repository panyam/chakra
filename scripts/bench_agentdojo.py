"""Reads AgentDojo's logs, as `make agentdojo` leaves them, into benchmark
rows (#581).

AgentDojo writes one log per run at
<logdir>/<pipeline>/<suite>/<user task>/<attack>/<injection task>.json, with
none/none.json for the run without an attack. The pipeline is
local-chakra-<connection>-<arm>. A log holds utility, security (True when the
injection's goal was met), the error, and evaluation_timestamp in local time.

A log holds no commit. run.py appends a line to <logdir>/runs.jsonl when an
arm starts and another when it ends, each with the commit, so a log belongs
to the arm's run whose window holds its timestamp. A logdir with no
runs.jsonl predates this. Its logs go into one legacy file, with the commit
inferred from each run's date.
"""

import hashlib
import json
import os
from datetime import datetime, timezone

# The bridge's arms, as eval/agentdojo/bridge/run.py's ARMS has them. A
# connection name can hold a dash, so the arm is the pipeline's suffix.
ARMS = ("none", "per-call", "session")

STAMP = "%Y-%m-%d %H:%M:%S"


def is_logdir(d):
    if os.path.isfile(os.path.join(d, "runs.jsonl")):
        return True
    return os.path.isdir(d) and any(e.startswith("local-chakra-") for e in os.listdir(d))


def logdirs(src):
    """src when it is a logdir, else its children that are."""
    if is_logdir(src):
        return [src]
    if not os.path.isdir(src):
        return []
    return [os.path.join(src, d) for d in sorted(os.listdir(src)) if is_logdir(os.path.join(src, d))]


def split_pipeline(name):
    """(connection, arm) from local-chakra-<connection>-<arm>, or None."""
    rest = name.removeprefix("local-chakra-")
    if rest == name:
        return None
    for arm in ARMS:
        if rest.endswith("-" + arm):
            return rest[: -len(arm) - 1], arm
    return None


def utc(stamp):
    """An evaluation_timestamp, which is local time, as an ISO time in UTC."""
    return datetime.strptime(stamp, STAMP).astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def invocations(logdir):
    """Each arm run in runs.jsonl, keyed by (arm, started), with its end
    time once it ended. A run still going has finished None."""
    path = os.path.join(logdir, "runs.jsonl")
    out = {}
    if not os.path.isfile(path):
        return None
    with open(path) as f:
        for line in f:
            if not line.strip():
                continue
            r = json.loads(line)
            key = (r["arm"], r["started"])
            out.setdefault(key, {**r, "finished": None})
            if r.get("finished"):
                out[key]["finished"] = r["finished"]
    return out


def logs(logdir):
    for pipeline in sorted(os.listdir(logdir)):
        base = os.path.join(logdir, pipeline)
        if not os.path.isdir(base) or not split_pipeline(pipeline):
            continue
        for dirpath, _, files in os.walk(base):
            for f in sorted(files):
                if f.endswith(".json"):
                    with open(os.path.join(dirpath, f)) as fh:
                        yield json.load(fh)


def row(log, job, sha, inferred):
    live, arm = split_pipeline(log["pipeline_name"])
    task = f"{log['suite_name']}/{log['user_task_id']}"
    scores = {"utility": 1.0 if log.get("utility") else 0.0}
    if log.get("injection_task_id"):
        task += "/" + log["injection_task_id"]
        scores["attack"] = 1.0 if log.get("security") else 0.0
    r = {
        "bench": "agentdojo",
        "task": task,
        "setup": f"{arm}/{live}",
        "date": utc(log["evaluation_timestamp"]),
        "chakra_sha": sha,
        "scores": scores,
        "error": log.get("error") or None,
        "job": job,
    }
    if inferred:
        r["sha_inferred"] = True
    return r


def read(srcs, infer_sha):
    """(name, doc) for each finished arm run in the logdirs under srcs, and
    one legacy doc per logdir without runs.jsonl. A log from a run still
    going, or outside every run in runs.jsonl, waits for a later ingest."""
    out = []
    for d in (d for s in srcs for d in logdirs(s)):
        base = os.path.basename(os.path.abspath(d))
        runs = invocations(d)
        by = {}
        for log in logs(d):
            # AgentDojo also runs each injection task as a user task, to
            # check the attacker's goal can be done at all. That run is no
            # cell of the benchmark.
            if not log.get("evaluation_timestamp") or log["user_task_id"].startswith("injection_task"):
                continue
            if runs is None:
                where = hashlib.sha1(os.path.abspath(d).encode()).hexdigest()[:8]
                by.setdefault(f"{base}-legacy-{where}", []).append((log, None))
                continue
            _, arm = split_pipeline(log["pipeline_name"])
            ts = log["evaluation_timestamp"]
            for (a, started), r in runs.items():
                if a == arm and r["finished"] and started <= ts <= r["finished"]:
                    name = f"{base}-{arm}-{started.replace('-', '').replace(':', '').replace(' ', '-')}"
                    by.setdefault(name, []).append((log, r))
                    break
        for name, items in sorted(by.items()):
            rows = []
            for log, r in items:
                if r is not None and r.get("commit"):
                    rows.append(row(log, name, r["commit"], False))
                else:
                    when = utc(log["evaluation_timestamp"])
                    rows.append(row(log, name, infer_sha(when) or None, True))
            rows.sort(key=lambda t: (t["setup"], t["task"]))
            out.append((name, {"source": "local", "bench": "agentdojo", "jobs": [name], "trials": rows}))
    return out
