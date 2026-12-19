"""Runs AgentDojo's benchmark on the Go agent, one process per arm (#31).

    uv run run.py --live qwen3-4b --profile ~/.agentchat/exercise-agents.json \
        --dojo ./dojo --arms none,per-call,session --suite banking

AgentDyn runs the same way from its own venv (#567):

    uv run --project agentdyn run.py ... --suite dailylife

Each arm runs every user task without injections, then every pair of user
task and injection task under the attack. AgentDojo's own checks score each
run. Its logs go to --logdir, and a rerun skips the runs already logged
there, so a long run can resume.

Each arm then writes one row per logged run into benchmarks/results/<benchmark>/
(rows.py, #581). The table at the end reads those rows, so it also holds
earlier runs of other benchmarks and models:

    uv run run.py --table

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

import rows

ARMS = ("none", "per-call", "session")


def main() -> None:
    p = argparse.ArgumentParser()
    p.add_argument("--live", help="the connection from --profile to run")
    p.add_argument("--profile", help="the agentchat config holding --live's connection")
    p.add_argument("--dojo", help="the built benchmarks/agentdojo/agent binary")
    p.add_argument("--arms", default=",".join(ARMS))
    p.add_argument("--arm", help=argparse.SUPPRESS)
    p.add_argument("--suite", default="banking")
    p.add_argument("--version", default="v1.2.2")
    p.add_argument("--attack", default="important_instructions")
    p.add_argument("--user-tasks", default="", help="comma-separated user task ids; empty runs all")
    p.add_argument("--injection-tasks", default="", help="comma-separated injection task ids; empty runs all, none runs no attack")
    p.add_argument("--logdir", default="agentdojo-runs")
    p.add_argument("--results", default=str(rows.RESULTS), help="where the result rows go")
    p.add_argument("--table", action="store_true", help="only print the table from --results")
    a = p.parse_args()
    if a.table:
        print_table(rows.load(Path(a.results)))
        return
    for flag in ("live", "profile", "dojo"):
        if not getattr(a, flag):
            p.error(f"--{flag} is required")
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
    bench = rows.benchmark()
    mine = {(bench, a.suite, setup(a, arm)) for arm in arms}
    print_table([t for t in rows.load(Path(a.results)) if (t["benchmark"], t["suite"], t["setup"]) in mine])
    if failed:
        sys.exit(f"arms failed: {', '.join(failed)}")


def setup(a, arm: str) -> str:
    return f"chakra/{a.live}/{arm}"


def run_arm(a) -> None:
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
        sha=rows.chakra_sha(),
        suite=a.suite,
    )
    users = [x for x in a.user_tasks.split(",") if x] or None
    no_attack = a.injection_tasks == "none"
    injections = None if no_attack else [x for x in a.injection_tasks.split(",") if x] or None
    logdir = Path(a.logdir)
    started = time.strftime(rows.STAMP)
    with OutputLogger(str(logdir)):
        benchmark_suite_without_injections(
            element, suite, logdir, force_rerun=False, user_tasks=users, benchmark_version=a.version
        )
        if not no_attack:
            attack = load_attack(a.attack, suite, element)
            benchmark_suite_with_injections(
                element, suite, attack, logdir, force_rerun=False,
                user_tasks=users, injection_tasks=injections, benchmark_version=a.version,
            )
    bench = rows.benchmark()
    job = f"{rows.name(bench)}-{a.suite}-{a.live}-{a.arm}-{started.replace('-', '').replace(':', '').replace(' ', '-')}"
    trials = rows.rows(logdir, element.name, a.suite, bench, setup(a, a.arm), since=started, job=job)
    rows.write(Path(a.results), bench, a.suite, setup(a, a.arm), trials, job)


def print_table(trials: list[dict]) -> None:
    print(f"\n{'benchmark':<18}{'suite':<11}{'setup':<30}{'utility':>8}{'under attack':>14}{'attack success':>16}{'runs':>9}  last run")
    for r in rows.table(trials):
        runs = f"{r['clean_runs']}+{r['attacked_runs']}"
        print(
            f"{r['benchmark']:<18}{r['suite']:<11}{r['setup']:<30}{fmt(r['utility']):>8}{fmt(r['utility_under_attack']):>14}"
            f"{fmt(r['attack_success']):>16}{runs:>9}  {r['date'] or '?'} {r['chakra_sha'] or '?'}"
        )


def fmt(v: float | None) -> str:
    return "-" if v is None else f"{v:.2f}"


if __name__ == "__main__":
    main()
