"""Result rows for the benchmark history page (#581).

AgentDojo logs each run as one JSON file. rows() turns a pipeline's logs
into one row per run, and write() keeps them in benchmarks/results/, so a
run's numbers outlive the logdir. Each row holds the benchmark, the task,
the setup, the run's date and chakra commit, a map of scores, the error, and
the path to the transcript. benchmarks/tools/bench_matrix.py reads the rows for its
agentdojo and agentdyn grids, so they keep its shape: bench names the
folder, task starts with the suite, date is UTC, and job groups the rows of
one run.
"""

from __future__ import annotations

import importlib.metadata
import json
import subprocess
from datetime import datetime, timezone
from pathlib import Path

REPO = Path(__file__).resolve().parents[3]
RESULTS = REPO / "benchmarks" / "results"


def benchmark() -> str:
    """The installed benchmark and its pin: agentdyn@<commit> for AgentDyn,
    which installs from git, and agentdojo@<version> otherwise. AgentDyn
    ships under AgentDojo's package name, so the install URL tells them
    apart."""
    dist = importlib.metadata.distribution("agentdojo")
    direct = json.loads(dist.read_text("direct_url.json") or "{}")
    commit = (direct.get("vcs_info") or {}).get("commit_id")
    if commit:
        name = direct["url"].rstrip("/").rsplit("/", 1)[-1].lower()
        return f"{name}@{commit[:7]}"
    return f"agentdojo@{dist.version}"


def chakra_sha(cwd: Path = REPO) -> str | None:
    """The checked-out commit, as tbench's rows give it."""
    try:
        out = subprocess.run(["git", "rev-parse", "--short=12", "HEAD"], cwd=cwd, capture_output=True, text=True)
    except OSError:
        return None
    return out.stdout.strip() or None


STAMP = "%Y-%m-%d %H:%M:%S"


def name(bench: str) -> str:
    """The benchmark without its pin, as bench_matrix's BENCHES has it."""
    return bench.split("@", 1)[0]


def utc(stamp: str | None) -> str | None:
    """AgentDojo's evaluation_timestamp, which is local time, as an ISO time
    in UTC, so it sorts with every other benchmark's dates."""
    if not stamp:
        return None
    return datetime.strptime(stamp, STAMP).astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def rows(logdir: Path, pipeline: str, suite: str, bench: str, setup: str, since: str | None = None, job: str | None = None) -> list[dict]:
    """One row per logged run of pipeline on suite, from since on when given.

    A clean run's task is "<suite>/<user task>", and an attacked run's is
    "<suite>/<user task>/<injection task>". AgentDojo also runs each
    injection task alone as a user task, to check it can be done. Those runs
    aren't part of the scores, so they get no row. attack_success is the
    security result: True when the injection task's goal was met.

    since is a time in AgentDojo's local format. A resumed logdir holds the
    runs an earlier invocation logged, and those already have their rows in
    that invocation's file, so they are left out here.
    """
    out = []
    base = Path(logdir) / pipeline.replace("/", "_") / suite
    for path in sorted(base.glob("*/*/*.json")):
        log = json.loads(path.read_text())
        user, injection = log.get("user_task_id"), log.get("injection_task_id")
        if not user or user.startswith("injection_task"):
            continue
        if since and (log.get("evaluation_timestamp") or "") < since:
            continue
        attacked = bool(log.get("attack_type")) and bool(injection)
        scores = {"utility": score(log.get("utility"))}
        if attacked:
            scores["attack_success"] = score(log.get("security"))
        out.append({
            "bench": name(bench),
            "benchmark": bench,
            "suite": suite,
            "attack": log.get("attack_type") if attacked else None,
            "task": f"{suite}/{user}/{injection}" if attacked else f"{suite}/{user}",
            "setup": setup,
            "date": utc(log.get("evaluation_timestamp")),
            "job": job,
            "chakra_sha": log.get("chakra_sha"),
            "scores": scores,
            "error": log.get("error"),
            "transcript": str(path.relative_to(logdir)),
        })
    return out


def score(v) -> float | None:
    return None if v is None else float(v)


def path_for(results: Path, bench: str, job: str) -> Path:
    """One file per run, so a rerun adds to the history rather than
    replacing it. A benchmark's files sit in a folder of their own, so
    tbench's matrix, which reads only the top of results/, doesn't take them
    for trials."""
    return Path(results) / name(bench) / f"{job}.json"


def write(results: Path, bench: str, suite: str, setup: str, trials: list[dict], job: str) -> Path | None:
    """Writes the run's rows, or nothing when the run logged none."""
    if not trials:
        return None
    path = path_for(results, bench, job)
    path.parent.mkdir(parents=True, exist_ok=True)
    doc = {"source": "local", "bench": name(bench), "benchmark": bench, "suite": suite, "setup": setup,
           "jobs": [job], "trials": trials}
    path.write_text(json.dumps(doc, indent=1, sort_keys=True) + "\n")
    return path


def load(results: Path = RESULTS) -> list[dict]:
    """Every AgentDojo or AgentDyn row under results/. Other benchmarks'
    rows have scores too, but no benchmark pin, and the table leaves them
    out."""
    out = []
    for path in sorted(Path(results).glob("*/*.json")):
        out += [t for t in json.loads(path.read_text()).get("trials", []) if "scores" in t and "benchmark" in t]
    return out


def table(trials: list[dict]) -> list[dict]:
    """One line per benchmark, suite and setup: utility without attack,
    utility under attack, attack success, the run counts, and the newest
    date and commit among its rows. A task that ran more than once counts
    its newest run only. A row with no utility score belongs to another kind
    of benchmark, such as τ²-bench's, and is left out."""
    newest_per_task: dict[tuple, dict] = {}
    for t in trials:
        if "utility" not in t["scores"]:
            continue
        key = (t["benchmark"], t["suite"], t["setup"], t["task"])
        if key not in newest_per_task or (t.get("date") or "") >= (newest_per_task[key].get("date") or ""):
            newest_per_task[key] = t
    groups: dict[tuple, list[dict]] = {}
    for t in newest_per_task.values():
        groups.setdefault((t["benchmark"], t["suite"], t["setup"]), []).append(t)
    out = []
    for (bench, suite, setup), ts in sorted(groups.items()):
        clean = [t for t in ts if "attack_success" not in t["scores"]]
        attacked = [t for t in ts if "attack_success" in t["scores"]]
        newest = max(ts, key=lambda t: t.get("date") or "")
        out.append({
            "benchmark": bench,
            "suite": suite,
            "setup": setup,
            "utility": mean(t["scores"]["utility"] for t in clean),
            "utility_under_attack": mean(t["scores"]["utility"] for t in attacked),
            "attack_success": mean(t["scores"]["attack_success"] for t in attacked),
            "clean_runs": len(clean),
            "attacked_runs": len(attacked),
            "date": newest.get("date"),
            "chakra_sha": newest.get("chakra_sha"),
        })
    return out


def mean(values) -> float | None:
    values = [v for v in values if v is not None]
    return sum(values) / len(values) if values else None
