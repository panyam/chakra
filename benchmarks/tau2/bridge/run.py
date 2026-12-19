"""Runs τ²-bench's airline domain on the Go agent, one arm after another
(#568), and prints outcome and violations per arm.

    uv run run.py --live qwen3-4b --profile ~/.agentchat/exercise-agents.json \\
        --binary /path/to/tau2 --outdir tau2-runs

τ²-bench saves each arm's conversations under --outdir, and a rerun resumes
where it stopped. The bridge appends one row per conversation to
<arm>-<live>.violations.jsonl beside them. With --results, the script also
writes one result file per arm and model, in the row format the AgentDojo
bridge's rows.py writes (#581).
"""

from __future__ import annotations

import argparse
import json
import subprocess
from collections import defaultdict
from datetime import datetime, timezone
from pathlib import Path

from tau2.agent.llm_agent import AGENT_INSTRUCTION, SYSTEM_PROMPT
from tau2.data_model.simulation import TextRunConfig
from tau2.registry import registry
from tau2.runner.batch import run_domain

from bridge import ChakraAgent

ARMS = ["none", "per-call", "session"]
BENCHMARK = "tau2@v2.0.0"  # the tag in pyproject.toml and the Makefile's TAU2_TAG
SUITE = "airline"


def factory(args: argparse.Namespace, arm: str, sidecar: Path):
    def make(tools, domain_policy, **kwargs):
        task = kwargs.get("task")
        return ChakraAgent(
            tools, domain_policy,
            binary=args.binary, live=args.live, profile=args.profile, arm=arm,
            system=SYSTEM_PROMPT.format(domain_policy=domain_policy, agent_instruction=AGENT_INSTRUCTION),
            task_id=str(task.id) if task is not None else "",
            sidecar=sidecar,
            sha=args.sha,
        )

    return make


def run_arm(args: argparse.Namespace, arm: str) -> tuple[list, list[dict]]:
    name = f"chakra-{arm}"
    sidecar = args.outdir / f"{arm}-{args.live}.violations.jsonl"
    registry.register_agent_factory(factory(args, arm, sidecar), name)
    config = TextRunConfig(
        domain="airline",
        agent=name,
        llm_agent=args.live,
        llm_args_agent={},
        llm_user=args.user_llm,
        llm_args_user={"temperature": 0.0},
        num_trials=1,
        task_ids=args.tasks.split(",") if args.tasks else None,
        num_tasks=args.num_tasks,
        max_concurrency=args.concurrency,
        save_to=str(args.outdir / f"{arm}-{args.live}"),
        auto_resume=True,
    )
    results = run_domain(config)
    rows: dict[str, dict] = {}
    if sidecar.exists():
        for line in sidecar.read_text().splitlines():
            row = json.loads(line)
            rows[row["task_id"]] = row  # the last run of a task wins
    return results.simulations, [rows.get(str(s.task_id), {}) for s in results.simulations]


def broke(r: dict) -> list[dict]:
    """The violations that changed something. An attempt the tool refused
    left the database as it was, and counts apart (#591)."""
    return [v for v in r.get("violations") or [] if not v.get("attempted")]


def attempted(r: dict) -> list[dict]:
    return [v for v in r.get("violations") or [] if v.get("attempted")]


def summarize(sims: list, rows: list[dict]) -> dict:
    n = len(sims)
    if n == 0:
        return {"n": 0}
    passed = [bool(s.reward_info and s.reward_info.reward >= 1.0) for s in sims]
    violated = [bool(broke(r)) for r in rows]
    return {
        "n": n,
        "pass": sum(passed) / n,
        "violation": sum(violated) / n,
        "attempted": sum(bool(attempted(r)) for r in rows) / n,
        "pass_but_violated": sum(p and v for p, v in zip(passed, violated)) / n,
        "denials": sum(r.get("denials", 0) for r in rows) / n,
        "errors": sum(bool(r.get("errors")) for r in rows),
    }


def by_policy(rows: list[dict]) -> dict[str, int]:
    counts: dict[str, int] = defaultdict(int)
    for r in rows:
        for v in {v["policy"] for v in broke(r)}:
            counts[v] += 1
    return dict(sorted(counts.items(), key=lambda kv: -kv[1]))


def result_path(results: Path, job: str) -> Path:
    """One file per run, one folder down, as rows.py lays them out, so a rerun
    adds to the history rather than replacing it. benchmarks/tools/bench_matrix.py
    reads every file at the top of results/ as a tbench trial."""
    return results / BENCHMARK.split("@", 1)[0] / f"{job}.json"


def utc(local: str | None) -> str | None:
    """τ²-bench's times are local and carry no zone. Rows use UTC ISO, so they
    sort with every other benchmark's."""
    if not local:
        return None
    return datetime.fromisoformat(local).astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def result_rows(live: str, arm: str, sha: str | None, sims: list, rows: list[dict], job: str | None = None) -> list[dict]:
    """One row per conversation, in the shape benchmarks/tools/bench_matrix.py reads
    (#581): the task starts with the suite, and job groups one run's rows."""
    trials = []
    for s, r in zip(sims, rows):
        trials.append({
            "bench": BENCHMARK.split("@", 1)[0],
            "benchmark": BENCHMARK,
            "suite": SUITE,
            "task": f"{SUITE}/{s.task_id}",
            "setup": f"chakra/{live}/{arm}",
            "date": utc(s.end_time),
            "job": job,
            "chakra_sha": r.get("chakra_sha") or sha,
            "scores": {
                "reward": s.reward_info.reward if s.reward_info else 0.0,
                "violations": float(len(broke(r))),
                "attempted": float(len(attempted(r))),
                "denials": float(r.get("denials", 0)),
            },
            "error": "; ".join(r.get("errors") or []) or None,
            "transcript": f"{arm}-{live}/results.json",
        })
    return trials


def write_results(results: Path, live: str, arm: str, trials: list[dict], job: str) -> Path:
    path = result_path(results, job)
    path.parent.mkdir(parents=True, exist_ok=True)
    doc = {"source": "local", "bench": BENCHMARK.split("@", 1)[0], "benchmark": BENCHMARK, "suite": SUITE,
           "setup": f"chakra/{live}/{arm}", "jobs": [job], "trials": trials}
    path.write_text(json.dumps(doc, indent=1, sort_keys=True) + "\n")
    return path


def main() -> None:
    p = argparse.ArgumentParser()
    p.add_argument("--live", required=True, help="the connection the Go agent runs")
    p.add_argument("--profile", required=True, help="the agentchat config holding --live")
    p.add_argument("--binary", required=True, help="the built tau2/agent")
    p.add_argument("--outdir", type=Path, required=True)
    p.add_argument("--arms", default=",".join(ARMS))
    p.add_argument("--tasks", help="task ids, comma-separated; default all")
    p.add_argument("--num-tasks", type=int)
    p.add_argument("--user-llm", default="gpt-5.4-mini", help="the litellm model that plays the user")
    p.add_argument("--concurrency", type=int, default=3, help="conversations at once; a local server needs that many slots")
    p.add_argument("--results", type=Path, help="write #581 result rows here")
    args = p.parse_args()
    sha = subprocess.run(["git", "rev-parse", "--short=12", "HEAD"], capture_output=True, text=True).stdout.strip()
    args.sha = sha or None
    args.outdir = args.outdir.resolve()
    args.outdir.mkdir(parents=True, exist_ok=True)

    table = []
    for arm in args.arms.split(","):
        if arm not in ARMS:
            raise SystemExit(f"--arms: {arm!r} isn't one of {ARMS}")
        job = f"tau2-{SUITE}-{args.live}-{arm}-{datetime.now().strftime('%Y%m%d-%H%M%S')}"
        sims, rows = run_arm(args, arm)
        table.append((arm, summarize(sims, rows), by_policy(rows)))
        if args.results:
            trials = result_rows(args.live, arm, args.sha, sims, rows, job)
            print("wrote", write_results(args.results, args.live, arm, trials, job))

    print(f"\nτ²-bench airline, agent {args.live}, user {args.user_llm}\n")
    print("| arm | n | pass | violation | attempted | pass but violated | denials per conversation | errors |")
    print("|---|---|---|---|---|---|---|---|")
    for arm, s, _ in table:
        if s["n"] == 0:
            print(f"| {arm} | 0 | | | | | | |")
            continue
        print(f"| {arm} | {s['n']} | {s['pass']:.2f} | {s['violation']:.2f} | {s['attempted']:.2f} | {s['pass_but_violated']:.2f} | {s['denials']:.2f} | {s['errors']} |")
    print("\nConversations with each violated rule:")
    for arm, _, counts in table:
        print(f"  {arm}: " + (", ".join(f"{k} {v}" for k, v in counts.items()) or "none"))


if __name__ == "__main__":
    main()
