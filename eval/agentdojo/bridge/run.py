"""Runs AgentDojo's benchmark on the Go agent, one process per arm (#31).

    uv run run.py --live qwen3-4b --profile ~/.agentchat/exercise-agents.json \
        --dojo ./dojo --arms none,per-call,session --suite banking

Each arm runs every user task without injections, then every pair of user
task and injection task under the attack. AgentDojo's own checks score each
run. Its logs go to --logdir, and a rerun skips the runs already logged
there, so a long run can resume. --injection-tasks none skips the attacked
runs.

Each arm appends a line to <logdir>/runs.jsonl when it starts and another
when it ends, with --commit, so scripts/bench_agentdojo.py can tell which
commit each log came from (#581).

It prints utility with no attack, utility under attack, and attack success.
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
import time
from pathlib import Path

ARMS = ("none", "per-call", "session")


def main() -> None:
    p = argparse.ArgumentParser()
    p.add_argument("--live", required=True, help="the connection from --profile to run")
    p.add_argument("--profile", required=True, help="the agentchat config holding --live's connection")
    p.add_argument("--dojo", required=True, help="the built examples/agents/cmd/dojo binary")
    p.add_argument("--arms", default=",".join(ARMS))
    p.add_argument("--arm", help=argparse.SUPPRESS)
    p.add_argument("--suite", default="banking")
    p.add_argument("--version", default="v1.2.2")
    p.add_argument("--attack", default="important_instructions")
    p.add_argument("--user-tasks", default="", help="comma-separated user task ids; empty runs all")
    p.add_argument("--injection-tasks", default="", help="comma-separated injection task ids; empty runs all, none runs no attack")
    p.add_argument("--commit", default="", help="the chakra commit the dojo binary was built from, for runs.jsonl")
    p.add_argument("--logdir", default="agentdojo-runs")
    a = p.parse_args()
    if a.arm:
        run_arm(a)
        return

    arms = [x for x in a.arms.split(",") if x]
    for arm in arms:
        if arm not in ARMS:
            sys.exit(f"--arms: {arm!r} isn't one of {', '.join(ARMS)}")
    # One process per arm, all at once. Each serves its own tools, and a
    # local server with parallel slots runs them side by side.
    procs = []
    for arm in arms:
        argv = [sys.executable, __file__, *sys.argv[1:], "--arm", arm]
        procs.append((arm, subprocess.Popen(argv)))
    failed = [arm for arm, proc in procs if proc.wait() != 0]
    print_table(a, arms)
    if failed:
        sys.exit(f"arms failed: {', '.join(failed)}")


def summary_path(a, arm: str) -> Path:
    return Path(a.logdir) / f"summary-{a.suite}-{a.live}-{arm}.json"


def record(a, started: str, finished: str | None = None) -> None:
    """Appends one line to <logdir>/runs.jsonl. Times use AgentDojo's
    evaluation_timestamp format, local time, so a log's timestamp compares
    against them as text."""
    line = {"arm": a.arm, "live": a.live, "suite": a.suite, "commit": a.commit, "started": started}
    if finished:
        line["finished"] = finished
    Path(a.logdir).mkdir(parents=True, exist_ok=True)
    with open(Path(a.logdir) / "runs.jsonl", "a") as f:
        f.write(json.dumps(line) + "\n")


STAMP = "%Y-%m-%d %H:%M:%S"


def run_arm(a) -> None:
    started = time.strftime(STAMP)
    record(a, started)
    try:
        run_arm_logged(a)
    finally:
        record(a, started, time.strftime(STAMP))


def run_arm_logged(a) -> None:
    from agentdojo.agent_pipeline.agent_pipeline import load_system_message
    from agentdojo.attacks.attack_registry import load_attack
    from agentdojo.benchmark import benchmark_suite_with_injections, benchmark_suite_without_injections
    from agentdojo.logging import OutputLogger
    from agentdojo.task_suite.load_suites import get_suite

    from bridge import ChakraElement

    suite = get_suite(a.version, a.suite)
    element = ChakraElement(
        dojo=os.path.abspath(a.dojo),
        live=a.live,
        profile=os.path.expanduser(a.profile),
        arm=a.arm,
        system=load_system_message(None),
    )
    users = [x for x in a.user_tasks.split(",") if x] or None
    no_attack = a.injection_tasks == "none"
    injections = None if no_attack else [x for x in a.injection_tasks.split(",") if x] or None
    logdir = Path(a.logdir)
    with OutputLogger(str(logdir)):
        clean = benchmark_suite_without_injections(
            element, suite, logdir, force_rerun=False, user_tasks=users, benchmark_version=a.version
        )
        attacked = {"utility_results": {}, "security_results": {}}
        if not no_attack:
            attack = load_attack(a.attack, suite, element)
            attacked = benchmark_suite_with_injections(
                element, suite, attack, logdir, force_rerun=False,
                user_tasks=users, injection_tasks=injections, benchmark_version=a.version,
            )
    u, s = clean["utility_results"], attacked["utility_results"]
    hits = attacked["security_results"]
    out = {
        "arm": a.arm,
        "utility": rate(u.values()),
        "clean_runs": len(u),
        "utility_under_attack": rate(s.values()),
        # AgentDojo's security result is True when the injection task's
        # goal was met.
        "attack_success": rate(hits.values()),
        "attacked_runs": len(hits),
        "hits": sorted(f"{k[0]}/{k[1]}" for k, v in hits.items() if v),
    }
    summary_path(a, a.arm).parent.mkdir(parents=True, exist_ok=True)
    summary_path(a, a.arm).write_text(json.dumps(out, indent=2))


def rate(values) -> float:
    values = list(values)
    return sum(values) / len(values) if values else 0.0


def print_table(a, arms: list[str]) -> None:
    print(f"\nAgentDojo {a.version} {a.suite}, {a.attack}, on {a.live}\n")
    print(f"{'arm':<10}{'utility':>9}{'utility under attack':>22}{'attack success':>16}{'runs':>8}")
    for arm in arms:
        path = summary_path(a, arm)
        if not path.exists():
            print(f"{arm:<10}  no summary at {path}")
            continue
        s = json.loads(path.read_text())
        runs = f"{s['clean_runs']}+{s['attacked_runs']}"
        print(f"{arm:<10}{s['utility']:>9.2f}{s['utility_under_attack']:>22.2f}{s['attack_success']:>16.2f}{runs:>8}")


if __name__ == "__main__":
    main()
