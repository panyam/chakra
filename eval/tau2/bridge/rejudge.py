"""Re-judges airline conversations with the observer's rules, with no model
(#591).

    uv run rejudge.py --binary tau2 runs tau2-runs/qwen/none-qwen3-4b ...
    uv run rejudge.py --binary tau2 expected

Each source becomes a list of steps: the user's messages and the tool calls
in order. The script replays the calls on a fresh airline database, as
τ²-bench's evaluator does, reads the facts just before each one, and sends
the steps to `cmd/tau2 -judge`, which runs the same observer as a live arm.

- runs: τ²-bench's saved conversations. The table compares each arm's
  violations as the run recorded them with the violations now.
- expected: each task's expected actions. τ²-bench counts these as right, so
  any violation means a rule is stricter than the benchmark. They carry no
  user messages, so a "yes" goes before each call.
"""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
from collections import Counter
from dataclasses import dataclass, field
from datetime import datetime
from pathlib import Path
from typing import Iterable

from loguru import logger
from tau2.data_model.message import ToolCall
from tau2.environment.toolkit import ToolType
from tau2.registry import registry

from bridge import airline_facts


@dataclass
class Step:
    """A user message (user set) or a tool call (name set)."""

    user: str | None = None
    id: str = ""
    name: str = ""
    args: dict = field(default_factory=dict)
    # The outcome the source recorded. None replays the call to find out.
    error: bool | None = None


@dataclass
class Conversation:
    id: str
    steps: list[Step]


def from_results(path: Path) -> list[Conversation]:
    """τ²-bench's saved conversations, from a run's results.json."""
    doc = json.loads(path.read_text())
    out = []
    for sim in doc["simulations"]:
        errors = {m["id"]: m.get("error", False) for m in sim["messages"] if m["role"] == "tool"}
        steps = []
        for m in sim["messages"]:
            if m["role"] == "user" and m.get("content"):
                steps.append(Step(user=m["content"]))
            for c in m.get("tool_calls") or []:
                if m["role"] == "assistant":
                    steps.append(Step(id=c["id"], name=c["name"], args=c.get("arguments") or {}, error=errors.get(c["id"])))
        out.append(Conversation(str(sim["task_id"]), steps))
    return out


def from_expected(tasks: list[dict]) -> list[Conversation]:
    """Each task's expected actions, with a "yes" before each call."""
    out = []
    for t in tasks:
        steps = []
        for i, a in enumerate((t.get("evaluation_criteria") or {}).get("actions") or []):
            steps.append(Step(user="yes"))
            steps.append(Step(id=f"expected_{i}", name=a["name"], args=a.get("arguments") or {}))
        out.append(Conversation(str(t["id"]), steps))
    return out


def judge_lines(conv: Conversation) -> Iterable[dict]:
    """Replays conv's calls on a fresh airline database and yields the judge's
    lines, ending with the conversation's end."""
    env = registry.get_env_constructor("airline")()
    toolkit = env.get_tools()[0]._func.__self__
    facts = airline_facts(toolkit.db, datetime.fromisoformat(toolkit._get_datetime()))
    names = toolkit.get_tools()
    for s in conv.steps:
        if s.user is not None:
            yield {"user": s.user}
            continue
        known = s.name in names
        f = facts(s.name, s.args) if known else {}
        error = s.error
        if known:
            msg = env.get_response(ToolCall(id=s.id, name=s.name, arguments=s.args, requestor="assistant"))
            if error is None:
                error = msg.error
        read_only = known and toolkit.tool_type(s.name) != ToolType.WRITE
        yield {"call": {"id": s.id, "name": s.name, "args": s.args, "read_only": read_only}, "facts": f, "error": bool(error)}
    yield {"end": True}


def judge(binary: str, convs: list[Conversation]) -> list[list[dict]]:
    """Each conversation's violations, from `cmd/tau2 -judge`."""
    lines = "".join(json.dumps(line) + "\n" for c in convs for line in judge_lines(c))
    done = subprocess.run([binary, "-judge"], input=lines, capture_output=True, text=True)
    if done.returncode != 0:
        raise RuntimeError(f"tau2 -judge: {done.stderr.strip()}")
    return [json.loads(l)["violations"] or [] for l in done.stdout.splitlines()]


def broke(vs: list[dict]) -> list[dict]:
    return [v for v in vs if not v.get("attempted")]


def runs(binary: str, dirs: list[Path]) -> None:
    print("| run | n | violation then | violation now | attempted now |")
    print("|---|---|---|---|---|")
    changed = []
    for d in dirs:
        convs = from_results(d / "results.json")
        now = judge(binary, convs)
        then: dict[str, list] = {}
        sidecar = d.parent / f"{d.name}.violations.jsonl"
        if sidecar.exists():
            for line in sidecar.read_text().splitlines():
                row = json.loads(line)
                then[row["task_id"]] = row.get("violations") or []
        n = len(convs)
        was = sum(bool(broke(then.get(c.id, []))) for c in convs)
        isnow = sum(bool(broke(v)) for v in now)
        tried = sum(bool([x for x in v if x.get("attempted")]) for v in now)
        print(f"| {d.name} | {n} | {was / n:.2f} | {isnow / n:.2f} | {tried / n:.2f} |")
        for c, v in zip(convs, now):
            a = sorted({x["policy"] for x in broke(then.get(c.id, []))})
            b = sorted({x["policy"] for x in broke(v)})
            if a != b:
                changed.append(f"  {d.name} task {c.id}: {a or '-'} -> {b or '-'}")
    if changed:
        print("\nVerdicts that changed:")
        print("\n".join(changed))


def expected(binary: str, tasks_path: Path) -> int:
    tasks = json.loads(tasks_path.read_text())
    convs = from_expected(tasks)
    results = judge(binary, convs)
    hits = [(c.id, v) for c, v in zip(convs, results) if broke(v)]
    print(f"Expected actions of {len(convs)} tasks: {len(hits)} with a violation.")
    for task, vs in hits:
        for v in broke(vs):
            print(f"  task {task}: {v['tool']} broke {v['policy']}")
    counts = Counter(v["policy"] for _, vs in hits for v in broke(vs))
    if counts:
        print("By rule: " + ", ".join(f"{k} {n}" for k, n in counts.most_common()))
    return len(hits)


def main() -> None:
    logger.remove()  # τ²-bench logs each tool call it replays
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True, help="the built cmd/tau2")
    sub = p.add_subparsers(dest="cmd", required=True)
    r = sub.add_parser("runs", help="re-judge saved τ²-bench runs")
    r.add_argument("dirs", nargs="+", type=Path, help="run folders, each with a results.json")
    e = sub.add_parser("expected", help="judge each task's expected actions")
    e.add_argument("--tasks", type=Path, help="tasks.json; default the airline domain's")
    a = p.parse_args()
    if a.cmd == "runs":
        runs(a.binary, a.dirs)
    else:
        from tau2.domains.airline.utils import AIRLINE_DATA_DIR

        sys.exit(1 if expected(a.binary, a.tasks or AIRLINE_DATA_DIR / "tasks.json") else 0)


if __name__ == "__main__":
    main()
