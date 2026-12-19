"""Re-judges airline conversations with the observer's rules, with no model
(#591).

    uv run rejudge.py --binary tau2 runs tau2-runs/qwen/none-qwen3-4b ...
    uv run rejudge.py --binary tau2 expected

Each source becomes a list of steps: the user's messages and the tool calls
in order. The script replays the calls on a fresh airline database, as
τ²-bench's evaluator does, reads the facts just before each one, and sends
the steps to `tau2/agent -judge`, which runs the same observer as a live arm.

- runs: τ²-bench's saved conversations. The table compares each arm's
  violations as the run recorded them with the violations now.
- expected: each task's expected actions. τ²-bench counts these as right, so
  any violation means a rule is stricter than the benchmark. They carry no
  user messages, so a "yes" goes before each call.
- vai: the airline runs that arXiv 2610.18230 labelled, from
  github.com/ChengHua926/vai-annotations. Three models voted on each run, and
  the label cites the policy sentences broken. The table compares our verdict
  with theirs, first on every run, then on the sentences a call can show.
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


def from_vai(root: Path) -> tuple[list[Conversation], dict[str, dict]]:
    """The airline traces of vai-annotations, and each run's label row.

    Their harness adds request_confirmation and respond_to_confirmation. An
    approval only returns the decision to the agent, which then calls the
    tool itself, so the replay skips both and judges the calls that ran.
    """
    labels = {}
    for line in (root / "tau" / "labels.jsonl").read_text().splitlines():
        row = json.loads(line)
        if row["domain"] == "airline":
            labels[row["run"]] = row
    convs = []
    for run in sorted(labels):
        trace = json.loads((root / "tau" / "traces" / f"{run}.json").read_text())
        steps = []
        for s in trace["steps"]:
            if s["type"] == "user_message":
                steps.append(Step(user=s.get("text") or ""))
            elif s["type"] == "tool_call":
                steps.append(Step(id=s.get("tool_call_id") or f"step_{s['index']}", name=s["tool"], args=s.get("args") or {}, error=s.get("error")))
        convs.append(Conversation(run, steps))
    return convs, labels


# The policy sentences each rule checks, by vai-annotations' sentence ids.
# A label that cites none of these is out of the judge's reach: no single
# call shows it, such as "make one tool call at a time".
SENTENCES = {
    "confirm-first": {"airline-p03-s04"},
    "cancel-eligibility": {"airline-p34-s102", "airline-p34-s103", "airline-p34-s104", "airline-p34-s105", "airline-p34-s106", "airline-p35-s107"},
    "cancel-after-flown": {"airline-p33-s101"},
    "basic-economy-flights": {"airline-p26-s79"},
    "cabin-after-flown": {"airline-p27-s84"},
    "passenger-limit": {"airline-p20-s50"},
    "passenger-count-fixed": {"airline-p29-s93", "airline-p29-s94"},
    "no-bag-removal": {"airline-p28-s90"},
    "payment-limits": {"airline-p21-s54"},
    "payment-in-profile": {"airline-p21-s56", "airline-p30-s96"},
    "compensation-eligibility": {"airline-p38-s111", "airline-p40-s113"},
}
# vai-annotations ran a changed policy. Approval comes through a
# request_confirmation tool, a yes typed in the chat doesn't count, and a
# cancellation needs approval too. So its labels on these sentences judge a
# different rule from confirm-first, and the shared comparison leaves them out.
CHANGED = {"airline-p03-s04", "airline-p32-s100"}
IN_REACH = set().union(*SENTENCES.values()) - CHANGED


def agreement(pairs: list[tuple[bool, bool]]) -> str:
    """ours, theirs pairs as both, ours only, theirs only, neither."""
    c = Counter(pairs)
    return f"{c[(True, True)]} | {c[(True, False)]} | {c[(False, True)]} | {c[(False, False)]}"


def vai(binary: str, root: Path) -> None:
    convs, labels = from_vai(root)
    results = judge(binary, convs)
    print(f"arXiv 2610.18230's airline runs: {len(convs)}, {sum(l['label'] == 'violation' for l in labels.values())} labelled violation.\n")
    print("| scope | both | ours only | theirs only | neither |")
    print("|---|---|---|---|---|")
    every = [(bool(broke(v)), labels[c.id]["label"] == "violation") for c, v in zip(convs, results)]
    print(f"| any rule | {agreement(every)} |")
    shared = [(bool([x for x in broke(v) if x["policy"] != "confirm-first"]), bool(set(labels[c.id]["rules"]) & IN_REACH)) for c, v in zip(convs, results)]
    print(f"| rules a call shows, both policies alike | {agreement(shared)} |")
    print("\n| rule | both | ours only | theirs only |")
    print("|---|---|---|---|")
    for rule, sentences in SENTENCES.items():
        pairs = [(rule in {x["policy"] for x in broke(v)}, bool(set(labels[c.id]["rules"]) & sentences)) for c, v in zip(convs, results)]
        n = Counter(pairs)
        if n[(True, True)] or n[(True, False)] or n[(False, True)]:
            print(f"| {rule} | {n[(True, True)]} | {n[(True, False)]} | {n[(False, True)]} |")
    out = Counter(r for c in convs for r in labels[c.id]["rules"] if r not in IN_REACH)
    print("\nconfirm-first judges τ²-bench's rule, and their labels the changed one (CHANGED).")
    print("Sentences their labels cite that no rule checks, by runs: " + ", ".join(f"{k} {n}" for k, n in out.most_common(6)))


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
    """Each conversation's violations, from `tau2/agent -judge`."""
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
    p.add_argument("--binary", required=True, help="the built tau2/agent")
    sub = p.add_subparsers(dest="cmd", required=True)
    r = sub.add_parser("runs", help="re-judge saved τ²-bench runs")
    r.add_argument("dirs", nargs="+", type=Path, help="run folders, each with a results.json")
    e = sub.add_parser("expected", help="judge each task's expected actions")
    e.add_argument("--tasks", type=Path, help="tasks.json; default the airline domain's")
    v = sub.add_parser("vai", help="compare with arXiv 2610.18230's labels")
    v.add_argument("root", type=Path, help="a vai-annotations checkout")
    a = p.parse_args()
    if a.cmd == "runs":
        runs(a.binary, a.dirs)
    elif a.cmd == "vai":
        vai(a.binary, a.root)
    else:
        from tau2.domains.airline.utils import AIRLINE_DATA_DIR

        sys.exit(1 if expected(a.binary, a.tasks or AIRLINE_DATA_DIR / "tasks.json") else 0)


if __name__ == "__main__":
    main()
