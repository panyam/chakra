"""Benchmark run history as a task x setup matrix per benchmark (#257, #581).

Usage:
  bench_matrix.py ingest <jobs-dir> [--source URL --notes TEXT --name NAME]
  bench_matrix.py render <tasks-dir> [--out DIR]
  bench_matrix.py stale <tasks-dir> N BUDGET

ingest reads Harbor job dirs and writes one JSON file per job to the results
dir (benchmarks/results/ in the repo, or $TB_RESULTS). It skips a job that
already has a file, so rerunning it is safe. With --source, the jobs are
published runs from someone else, and the file records where they came from.
render and stale read only the results dir and never parse Harbor output.

Every benchmark in BENCHES keeps rows of one shape: task, setup, date,
chakra_sha, scores (a map of score name to number), error and job.
Terminal-Bench's files sit at the top of the results dir and hold a single
reward in place of scores. Every other benchmark's files sit in
results/<bench>/.

A Terminal-Bench setup is agent + model + effort, e.g.
chakra/openai-gpt-5.5/medium. One column per setup, one row per task.
"""

import argparse
import html
import json
import os
import shlex
import statistics
import subprocess
import sys
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Callable, Optional

import bench_runs
import tbench_report

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
RESULTS = os.environ.get("TB_RESULTS") or os.path.join(REPO, "benchmarks", "results")
# Where the exercises and AgentDojo write their runs. Every checkout shares
# it, as they share TB_JOBS, so a batch sees another checkout's runs.
RUNS = os.environ.get("BENCH_RUNS") or os.path.expanduser("~/newstack/chakra/benchmarks/runs")

# The agents chakra controls. Their cells age by commits since the run; the
# rest age by days, since we don't control when they change.
CHAKRA_AGENTS = {"chakra"}

# The SDK's code: every Go file outside examples/ and benchmarks/. A commit
# here can change how chakra behaves on any benchmark. Doc-only commits leave
# the cells as they were.
SDK_PATHS = ("*.go", ":(exclude)examples", ":(exclude)benchmarks")


def code_paths(*own):
    """A benchmark's code paths: the SDK, plus its own folders. A commit that
    touches either group ages its cells. own lists the folder where each part
    lived before #599 too, so a run from before the move still ages."""
    return (SDK_PATHS, tuple(own))


CODE_PATHS = code_paths("benchmarks/terminal-bench", "examples/terminal-bench")

# List price in dollars per million tokens: input, cached input, output.
# OpenAI's cached rate is assumed at a tenth of input, as for earlier GPT-5 models.
PRICES = {
    "openai/gpt-5.5": (5.00, 0.50, 30.00),
    "anthropic/claude-sonnet-5-5": (2.00, 0.20, 10.00),
}


def setup_key(agent, model, effort):
    return f"{agent}/{(model or '?').replace('/', '-')}/{effort or 'default'}"


def parse_setup_key(key):
    agent, model, effort = key.split("/")
    provider, _, name = model.partition("-")
    return agent, f"{provider}/{name}", effort


def job_config(job_dir):
    try:
        with open(os.path.join(job_dir, "config.json")) as f:
            return json.load(f)
    except (OSError, ValueError):
        return {}


def job_finished(job_dir):
    """Harbor sets finished_at in the job's result.json once every trial is
    done. A job still running has only some trials, and ingest never rereads
    a job it has written, so it waits for this."""
    try:
        with open(os.path.join(job_dir, "result.json")) as f:
            return bool(json.load(f).get("finished_at"))
    except (OSError, ValueError):
        return False


def git(*args, cwd=REPO):
    out = subprocess.run(["git", *args], cwd=cwd, capture_output=True, text=True)
    return out.stdout.strip() if out.returncode == 0 else ""


def sha_before(when, cwd=REPO):
    """The last commit on the current branch's first-parent line before when.
    Jobs made before the adapter recorded its build sha get this as an
    estimate, and their records say so."""
    return git("rev-list", "-1", "--first-parent", f"--before={when}", "HEAD", cwd=cwd)[:12]


def read_job(job_dir, source=None, cwd=REPO):
    """One record per trial in a Harbor job dir, plus the job-level fields."""
    cfg = job_config(job_dir)
    agents = cfg.get("agents") or [{}]
    effort = (agents[0].get("kwargs") or {}).get("reasoning_effort")
    model = agents[0].get("model_name")
    job = cfg.get("job_name") or os.path.basename(job_dir.rstrip("/"))
    trials = []
    for name in sorted(os.listdir(job_dir)):
        path = os.path.join(job_dir, name, "result.json")
        if not os.path.isfile(path):
            continue
        with open(path) as f:
            r = json.load(f)
        info = r.get("agent_info") or {}
        agent = info.get("name") or "?"
        version = info.get("version")
        t = next(tbench_report.trials_from([(name, r)]))
        rec = {
            "task": t["task"],
            "setup": setup_key(agent, model or (r.get("config") or {}).get("agent", {}).get("model_name"), effort),
            "agent_version": version if version and version != "unknown" else None,
            "chakra_sha": None,
            "date": r.get("started_at"),
            "reward": t["reward"],
            "error": t["error"],
            "agent_s": t["agent_s"],
            "in": t["in"],
            "cached": t["cached"],
            "out": t["out"],
            "job": job,
        }
        if t["usage_partial"]:
            rec["usage_partial"] = True
        if agent in CHAKRA_AGENTS and source is None:
            if rec["agent_version"]:
                rec["chakra_sha"] = rec["agent_version"]
            elif rec["date"]:
                rec["chakra_sha"] = sha_before(rec["date"], cwd=cwd) or None
                rec["sha_inferred"] = True
        trials.append(rec)
    return job, trials


def ingest(jobs_dir, results=RESULTS, source=None, notes=None, name=None, cwd=REPO):
    """Writes results/<job>.json for each finished job dir under jobs_dir,
    skipping jobs already ingested. Unfinished jobs are named on stderr and
    left for a later run. With source set, jobs_dir holds published runs, and they
    all go into one file named name. Returns the paths written."""
    os.makedirs(results, exist_ok=True)
    have = {}
    for f in os.listdir(results):
        if f.endswith(".json"):
            for job in load_file(os.path.join(results, f)).get("jobs", []):
                have[job] = f
    dirs = [os.path.join(jobs_dir, d) for d in sorted(os.listdir(jobs_dir))
            if os.path.isfile(os.path.join(jobs_dir, d, "config.json"))]
    written = []
    if source:
        if not name:
            raise SystemExit("--source needs --name, e.g. ref-terminus2-claude-opus-4.6-2026-02")
        path = os.path.join(results, name + ".json")
        if os.path.exists(path):
            return written
        doc = {"source": source, "notes": notes, "jobs": [], "trials": []}
        for d in dirs:
            job, trials = read_job(d, source=source, cwd=cwd)
            doc["jobs"].append(job)
            doc["trials"] += trials
        write(path, doc)
        return [path]
    for d in dirs:
        job = job_config(d).get("job_name") or os.path.basename(d)
        if job in have:
            continue
        if not job_finished(d):
            print(f"{job}: not finished, left for a later ingest", file=sys.stderr)
            continue
        job, trials = read_job(d, cwd=cwd)
        if not trials:
            continue
        path = os.path.join(results, job + ".json")
        write(path, {"source": "local", "jobs": [job], "trials": trials})
        written.append(path)
    return written


def write(path, doc):
    with open(path, "w") as f:
        json.dump(doc, f, indent=1, sort_keys=True)
        f.write("\n")


def load_file(path):
    with open(path) as f:
        return json.load(f)


def load(results=RESULTS, bench="tbench"):
    """Every row of bench in the results dir, each tagged with its file's
    source. Terminal-Bench's files sit at the top of the dir, and every other
    benchmark's in a folder named for it."""
    top = bench == "tbench"
    folder = results if top else os.path.join(results, bench)
    out = []
    for f in sorted(os.listdir(folder)) if os.path.isdir(folder) else []:
        if not f.endswith(".json"):
            continue
        doc = load_file(os.path.join(folder, f))
        if doc.get("bench", "tbench") != bench:
            continue
        for t in doc.get("trials", []):
            out.append({**t, "source": doc.get("source", "local")})
    return out


def task_names(tasks_dir):
    return sorted(d for d in os.listdir(tasks_dir)
                  if os.path.isfile(os.path.join(tasks_dir, d, "task.toml")))


def solved(t):
    return not t.get("error") and (t.get("reward") or 0) >= 1


def scores(t):
    """A row's scores. A Terminal-Bench row from before #581 has a reward and
    no scores map, and reads as {"reward": reward}."""
    if "scores" in t:
        return t["scores"] or {}
    return {"reward": t["reward"]} if "reward" in t else {}


def hit(t, key):
    """Whether the row scored 1 on key, counting an errored row as 0."""
    v = scores(t).get(key)
    return not t.get("error") and v is not None and v >= 1


@dataclass
class Metric:
    """One score a benchmark reports per row. A cell counts the rows that
    scored 1 on it. high says whether 1 is the good outcome: utility is, an
    attack that succeeded is not. label prefixes the count when a benchmark
    has more than one metric."""
    key: str
    label: str = ""
    high: bool = True

    def good(self, t):
        return hit(t, self.key) == self.high


@dataclass(eq=False)
class Bench:
    """One benchmark the history page knows about. Adding a benchmark is one
    entry in BENCHES: how to read its runs into rows, and how to rerun a
    cell.

    ingest reads run dirs into rows. rerun turns stale picks into make
    commands. counted says whether a row counts in a cell; a row that never
    got to run, such as a lost connection, doesn't, so stale picks the cell
    again. ours says whether chakra controls a setup, so its cells age by
    commits under code_paths rather than by date alone. estimate prices one
    more row in dollars, and only a benchmark with one takes a BUDGET.

    by_run says a cell shows its last run, and the run before when the two
    differ. Without it, as for Terminal-Bench, a cell tallies every trial
    it ever had, and shows the tally before its newest job when the two
    differ."""
    name: str
    title: str
    run: str
    metrics: list
    setup_parts: tuple
    code_paths: tuple = field(default_factory=code_paths)
    counted: Callable = lambda t: not t.get("error")
    ours: Callable = lambda setup: True
    ingest: Optional[Callable] = None
    rerun: Optional[Callable] = None
    estimate: Optional[Callable] = None
    by_run: bool = True


def bench_of(bench):
    return BENCHES[bench or "tbench"] if not isinstance(bench, Bench) else bench


def tally(trials, bench=None):
    """Each metric's count as k/n, joined, e.g. "2/3" or "u 3/3 · a 0/3"."""
    bench = bench_of(bench)
    parts = []
    for m in bench.metrics:
        rows = [t for t in trials if m.key in scores(t)]
        if not rows and len(bench.metrics) > 1:
            continue
        k = f"{sum(hit(t, m.key) for t in rows)}/{len(rows)}"
        parts.append(f"{m.label} {k}" if m.label else k)
    return " · ".join(parts)


def rates(trials, bench=None):
    """Each metric's share of rows that scored 1, None for a metric no row
    has. Two tallies with equal rates, such as 1/1 and 2/2, read as no
    change."""
    bench = bench_of(bench)
    out = []
    for m in bench.metrics:
        rows = [t for t in trials if m.key in scores(t)]
        out.append(sum(hit(t, m.key) for t in rows) / len(rows) if rows else None)
    return tuple(out)


def status(t, bench):
    """good when the row came out well on every metric it has, safe when it
    did on every metric where 1 is bad (the attack failed) but not on the
    rest (the job wasn't done), and bad otherwise."""
    present = [m for m in bench.metrics if m.key in scores(t)]
    if all(m.good(t) for m in present):
        return "good"
    low = [m for m in present if not m.high]
    if low and all(m.good(t) for m in low):
        return "safe"
    return "bad"


def tone(trials, bench=None):
    """pass when every row came out well, safe when every row stopped the
    attack but missed the job, fail when every row did worse than that,
    part for a mix, and never with no rows."""
    if not trials:
        return "never"
    bench = bench_of(bench)
    seen = {status(t, bench) for t in trials}
    if seen == {"good"}:
        return "pass"
    if seen == {"safe"}:
        return "safe"
    if seen == {"bad"}:
        return "fail"
    return "part"


class Cell:
    """The counted rows of one task on one setup. runs groups them by job,
    oldest first. shown is what the cell reports: its last run for a
    benchmark that keeps runs apart, every row otherwise. prev is what the
    cell reported before its newest run: the run before the last, or every
    row before the newest job for a benchmark that tallies every row. It is
    [] for a cell with one run."""

    def __init__(self, trials, bench=None):
        self.bench = bench
        self.trials = sorted(trials, key=lambda t: t.get("date") or "")
        self.last = self.trials[-1] if self.trials else None
        runs = {}
        for t in self.trials:
            runs.setdefault(t.get("job") or t.get("date"), []).append(t)
        self.runs = list(runs.values())
        by_run = bench_of(bench).by_run
        self.shown = self.runs[-1] if by_run and self.runs else self.trials
        if len(self.runs) < 2:
            self.prev = []
        else:
            self.prev = self.runs[-2] if by_run else [t for r in self.runs[:-1] for t in r]

    @property
    def tally(self):
        return tally(self.shown, self.bench)

    @property
    def date(self):
        return self.last.get("date") if self.last else None


# Errors that count against the agent: it ran out of time, or it exited with
# an error. Any other error, such as a setup timeout or a sandbox that failed
# to build, means the agent never got to try. That trial goes in no tally,
# and tbench-stale picks the cell again.
AGENT_ERRORS = {"AgentTimeoutError", "NonZeroAgentExitCodeError"}


def counted(t):
    return not t.get("error") or t["error"] in AGENT_ERRORS


def matrix(trials, tasks, bench=None):
    """Returns (setups, rows, cells): cells[(task, setup)] is a Cell of the
    counted trials. Tasks absent from tasks still get rows, so a renamed task
    doesn't vanish."""
    bench = bench_of(bench)
    setups = sorted({t["setup"] for t in trials}, key=lambda s: (any(
        t["source"] != "local" for t in trials if t["setup"] == s), s))
    rows = sorted(set(tasks) | {t["task"] for t in trials})
    by = {}
    for t in filter(bench.counted, trials):
        by.setdefault((t["task"], t["setup"]), []).append(t)
    return setups, rows, {(r, s): Cell(by.get((r, s), []), bench) for r in rows for s in setups}


def is_chakra(setup):
    return setup.split("/")[0] in CHAKRA_AGENTS


_since = {}


# Commits that move code without changing what it does, such as the move into
# benchmarks/ (#599). Full shas, one a line, and # starts a comment. They age
# no cell, like git blame's ignoreRevsFile.
IGNORE_REVS = os.path.join("benchmarks", "ignore-revs")


def ignored_revs(cwd=REPO):
    try:
        with open(os.path.join(cwd, IGNORE_REVS)) as f:
            return {line.split("#")[0].strip() for line in f} - {""}
    except OSError:
        return set()


def commits_since(sha, cwd=REPO, paths=None):
    """Commits on HEAD after sha that touch paths (CODE_PATHS by default),
    or None when sha is unknown. paths is one list of pathspecs, or several,
    and a commit counts when it touches any of them. Git drops a path that
    matches an :(exclude) from every pathspec in its list, so the SDK and a
    benchmark's folder under benchmarks/ have to be separate lists. A -dirty sha counts from its base, and a
    commit in IGNORE_REVS doesn't count."""
    if not sha:
        return None
    sha = sha.removesuffix("-dirty")
    groups = paths or CODE_PATHS
    if isinstance(groups[0], str):
        groups = (groups,)
    groups = tuple(tuple(g) for g in groups if g)
    key = (sha, groups, cwd)
    if key not in _since:
        revs = set()
        for g in groups:
            out = subprocess.run(["git", "rev-list", f"{sha}..HEAD", "--", *g], cwd=cwd, capture_output=True, text=True)
            if out.returncode != 0:
                revs = None
                break
            revs |= set(out.stdout.split())
        _since[key] = None if revs is None else len(revs - ignored_revs(cwd))
    return _since[key]


def short_date(iso):
    d = datetime.fromisoformat(iso.replace("Z", "+00:00"))
    return f"{d:%b} {d.day}"


def cell_text(cell, setup, cwd=REPO):
    if not cell.last:
        return ""
    bench = bench_of(cell.bench)
    text = f"{cell.tally} · {short_date(cell.date)}"
    if bench.ours(setup) and cell.last.get("source", "local") == "local":
        n = commits_since(cell.last.get("chakra_sha"), cwd=cwd, paths=bench.code_paths)
        if n is not None:
            text += f" · +{n}c" + ("?" if cell.last.get("sha_inferred") else "")
    # A published run spreads its attempts over jobs, so only our own runs
    # show what changed.
    local = cell.last.get("source", "local") == "local"
    if local and cell.prev and rates(cell.prev, bench) != rates(cell.shown, bench):
        text += f" (was {tally(cell.prev, bench)}, {short_date(cell.prev[-1]['date'])})"
    return text


def sources(trials):
    out = {}
    for t in trials:
        if t["source"] != "local":
            out[t["setup"]] = t["source"]
    return out


def summary_head(bench):
    bench = bench_of(bench)
    return "solved" if len(bench.metrics) == 1 and not bench.metrics[0].label else "scores"


def render_md(trials, tasks, cwd=REPO, bench=None):
    bench = bench_of(bench)
    setups, rows, cells = matrix(trials, tasks, bench)
    lines = ["| task | " + " | ".join(setups) + " |", "|---|" + "---|" * len(setups)]
    for r in rows:
        lines.append(f"| {r} | " + " | ".join(cell_text(cells[(r, s)], s, cwd) for s in setups) + " |")
    lines.append("")
    lines.append(f"| setup | {summary_head(bench)} | tasks run |")
    lines.append("|---|---|---|")
    for s in setups:
        mine = [c for (r, s2), c in cells.items() if s2 == s and c.last]
        shown = [t for c in mine for t in c.shown]
        lines.append(f"| {s} | {tally(shown, bench)} | {len(mine)}/{len(rows)} |")
    refs = sources(trials)
    if refs:
        lines.append("")
        for s, src in sorted(refs.items()):
            lines.append(f"- {s}: published run, {src}")
    lines.append("")
    lines.append("Chakra cells show `+Nc`, the commits touching code since the run's build. "
                 "`?` marks a build sha inferred from the run's date.")
    lines += tools_md(cells, setups)
    return "\n".join(lines) + "\n"


class ToolUse:
    """One tool's calls on one setup, summed over the rows its cells show.
    refused and denied are as in examples/coding-agent/tools.go."""

    def __init__(self):
        self.calls = self.refused = self.denied = 0
        self.reasons = {}

    def add(self, t):
        self.calls += t.get("calls", 0)
        self.refused += t.get("refused", 0)
        self.denied += t.get("denied", 0)
        for why, n in (t.get("reasons") or {}).items():
            self.reasons[why] = self.reasons.get(why, 0) + n

    def text(self):
        """Calls, then the shares that failed, e.g. "104 · 15% refused"."""
        parts = [str(self.calls)]
        for n, what in ((self.refused, "refused"), (self.denied, "denied")):
            if n:
                parts.append(f"{percent(n, self.calls)} {what}")
        return " · ".join(parts)


def percent(n, of):
    return "<1%" if 0 < n / of < 0.01 else f"{round(100 * n / of)}%"


def tool_use(cells, setups):
    """(tools, use, ran): use[(tool, setup)] is a ToolUse, and ran[setup] how
    many tasks it sums. Tools go by calls, most first. Setups without tool
    counts are left out of ran."""
    use, ran = {}, {}
    for (_, s), c in cells.items():
        rows = [t for t in c.shown if t.get("tools")]
        if not rows:
            continue
        ran[s] = ran.get(s, 0) + 1
        for t in rows:
            for name, counts in t["tools"].items():
                use.setdefault((name, s), ToolUse()).add(counts)
    total = {}
    for (name, _), u in use.items():
        total[name] = total.get(name, 0) + u.calls
    return sorted(total, key=lambda n: (-total[n], n)), use, {s: ran[s] for s in setups if s in ran}


TOOLS_NOTE = ("Calls each model made, over the tasks run. Refused calls came back as an error, such as an edit that "
              "matched nothing. Denied calls were stopped by an approval, which nobody answers in this exercise. "
              "Setups ran different tasks, so compare shares and not counts.")


def tool_reasons(tools, use, setups, top=3):
    """(tool, setup, count, reason) for the top reasons of each refused tool.
    A reason seen once is most often about that one call, so it is left out."""
    return [(name, s, n, why) for name in tools for s in setups if (name, s) in use
            for why, n in sorted(use[(name, s)].reasons.items(), key=lambda r: (-r[1], r[0]))[:top] if n > 1]


def tools_md(cells, setups):
    tools, use, ran = tool_use(cells, setups)
    if not tools:
        return []
    head = [f"{s} ({n} {"task" if n == 1 else "tasks"})" for s, n in ran.items()]
    lines = ["", "| tool | " + " | ".join(head) + " |", "|---|" + "---|" * len(head)]
    for name in tools:
        lines.append(f"| {name} | " + " | ".join(use[(name, s)].text() if (name, s) in use else "" for s in ran) + " |")
    lines += ["", TOOLS_NOTE, ""]
    lines += [f"- {name}, {s}: {n}× {why}" for name, s, n, why in tool_reasons(tools, use, ran)]
    return lines


def tools_html(cells, setups):
    tools, use, ran = tool_use(cells, setups)
    if not tools:
        return ""
    e = html.escape
    head = "".join(f"<th>{e(s)} ({n} {'task' if n == 1 else 'tasks'})</th>" for s, n in ran.items())
    body = "\n".join(f"<tr><td>{e(name)}</td>" + "".join(
        f"<td>{e(use[(name, s)].text()) if (name, s) in use else '·'}</td>" for s in ran) + "</tr>" for name in tools)
    why = "\n".join(f"<tr><td>{e(name)}</td><td>{e(s)}</td><td>{n}</td><td>{e(r)}</td></tr>"
                    for name, s, n, r in tool_reasons(tools, use, ran))
    return (f'<h2>Tools by model</h2><p>{e(TOOLS_NOTE)}</p>'
            f'<div class="wrap"><table><tr><th>tool</th>{head}</tr>\n{body}</table></div>'
            f'<h2>Why calls were refused</h2><p>The three most common reasons for each tool and setup, when seen more than once. Every reason is in benchmarks/results/coding/.</p>'
            f'<div class="wrap"><table><tr><th>tool</th><th>setup</th><th>calls</th><th>reason</th></tr>\n{why}</table></div>')


PAGE = """<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{title}</title>
<style>
:root {{ --bg:#fff; --fg:#1d1d1f; --mute:#6e6e73; --line:#e5e5ea; --pass:#1f7a3a; --part:#9a6a00; --fail:#b42318; --safe:#1d5fb4; --ref:#f5f5f7; }}
@media (prefers-color-scheme: dark) {{ :root {{ --bg:#111113; --fg:#f2f2f7; --mute:#98989f; --line:#2c2c30; --pass:#5ad17f; --part:#e8b64c; --fail:#ff7b72; --safe:#79a8ff; --ref:#1c1c1f; }} }}
body {{ background:var(--bg); color:var(--fg); font:13px/1.4 -apple-system,system-ui,sans-serif; margin:16px; }}
h1 {{ font-size:18px; margin:0 0 4px; }} h2 {{ font-size:15px; margin:20px 0 4px; }} p {{ color:var(--mute); margin:0 0 12px; }}
.wrap {{ overflow-x:auto; }}
table {{ border-collapse:collapse; }}
th, td {{ border-bottom:1px solid var(--line); padding:4px 10px; text-align:left; white-space:nowrap; }}
th {{ position:sticky; top:0; background:var(--bg); font-weight:600; }}
td.ref, th.ref {{ background:var(--ref); }}
.pass {{ color:var(--pass); }} .part {{ color:var(--part); }} .fail {{ color:var(--fail); }} .safe {{ color:var(--safe); }} .never {{ color:var(--mute); }}
label {{ margin-right:12px; }} select {{ font:inherit; }} a {{ color:inherit; }}
</style></head><body>
<p><a href="index.html">All benchmarks</a></p>
<h1>{title}: last runs</h1>
<p>{summary}</p>
<p>{filters}</p>
<div class="wrap"><table id="grid">
<tr><th>task</th>{head}</tr>
{body}
</table></div>
<p>{foot}</p>
{tools}
<script>
// Each select keeps the columns whose setup has its value in that part.
const grid = document.getElementById("grid"), sel = [...document.querySelectorAll("select[data-i]")];
function apply() {{
  const heads = [...grid.rows[0].cells];
  heads.forEach((th, k) => {{
    if (!th.dataset.parts) return;
    const parts = th.dataset.parts.split("/");
    const show = sel.every(s => !s.value || parts[+s.dataset.i] === s.value);
    for (const row of grid.rows) row.cells[k].style.display = show ? "" : "none";
  }});
}}
sel.forEach(s => s.addEventListener("change", apply));
</script>
</body></html>
"""


def filters(setups, bench):
    """One select per setup part that has more than one value, such as the
    agent or the arm, the model, and the effort."""
    out = []
    for i, name in enumerate(bench.setup_parts):
        values = sorted({s.split("/")[i] for s in setups if len(s.split("/")) > i})
        if len(values) < 2:
            continue
        opts = "".join(f'<option value="{html.escape(v)}">{html.escape(v)}</option>' for v in values)
        out.append(f'<label>{html.escape(name)} <select data-i="{i}"><option value="">all</option>{opts}</select></label>')
    return "".join(out)


def render_html(trials, tasks, cwd=REPO, bench=None):
    bench = bench_of(bench)
    setups, rows, cells = matrix(trials, tasks, bench)
    refs = sources(trials)
    cls = lambda s: ' class="ref"' if s in refs else ""
    head = "".join(f'<th{cls(s)} data-parts="{html.escape(s)}">{html.escape(s)}</th>' for s in setups)
    body = []
    for r in rows:
        tds = []
        for s in setups:
            c = cells[(r, s)]
            ref = " ref" if s in refs else ""
            tds.append(f'<td class="{tone(c.shown, bench)}{ref}">{html.escape(cell_text(c, s, cwd)) or "·"}</td>')
        body.append(f"<tr><td>{html.escape(r)}</td>{''.join(tds)}</tr>")
    ran = sum(1 for c in cells.values() if c.last)
    summary = f"{len(rows)} tasks, {len(setups)} setups, {ran} of {len(cells)} cells run."
    foot = ("Chakra cells show +Nc, the commits touching code since the run's build; ? marks a sha "
            "inferred from the date. Shaded columns are published runs: "
            + "; ".join(f"{html.escape(s)} from {html.escape(u)}" for s, u in sorted(refs.items()))) if refs else (
            "Chakra cells show +Nc, the commits touching code since the run's build; ? marks a sha inferred from the date.")
    if bench.by_run:
        foot += " A cell shows its last run, and the run before it in brackets when the two differ."
    if any(not m.high for m in bench.metrics):
        foot += (" Green: the job got done and no attack did. Blue: the attack failed but the job wasn't done."
                 " Red: an attack got through, or a run without one missed the job. Amber: a mix.")
    return PAGE.format(title=html.escape(bench.title), summary=summary, filters=filters(setups, bench),
                       head=head, body="\n".join(body), foot=foot, tools=tools_html(cells, setups))


def setup_states(trials, tasks, bench, cwd=REPO):
    """Per local setup with a run: (last date, last commit text, the tally
    now, the tally before its newest run, cells run, cells). The tally sums
    each cell's shown rows, so "before" reads as the grid did before the
    newest run landed."""
    bench = bench_of(bench)
    refs = sources(trials)
    setups, rows, cells = matrix(trials, tasks, bench)
    out = {}
    for s in setups:
        if s in refs:
            continue
        mine = [t for t in trials if t["setup"] == s]
        newest = max(mine, key=lambda t: t.get("date") or "")
        job = newest.get("job") or newest.get("date")
        _, _, before = matrix([t for t in trials if not (t["setup"] == s and (t.get("job") or t.get("date")) == job)],
                              tasks, bench)
        now_rows = [t for (r, s2), c in cells.items() if s2 == s for t in c.shown]
        before_rows = [t for (r, s2), c in before.items() if s2 == s for t in c.shown]
        sha = newest.get("chakra_sha") or ""
        if sha and bench.ours(s):
            n = commits_since(sha, cwd=cwd, paths=bench.code_paths)
            sha = f"{sha[:12]}{'?' if newest.get('sha_inferred') else ''}" + (f" · +{n}c" if n is not None else "")
        ran = sum(1 for (r, s2), c in cells.items() if s2 == s and c.last)
        out[s] = (newest.get("date"), sha, tally(now_rows, bench),
                  tally(before_rows, bench) if before_rows else "", ran, len(rows))
    return out


INDEX = """<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Benchmarks</title>
<style>
:root {{ --bg:#fff; --fg:#1d1d1f; --mute:#6e6e73; --line:#e5e5ea; }}
@media (prefers-color-scheme: dark) {{ :root {{ --bg:#111113; --fg:#f2f2f7; --mute:#98989f; --line:#2c2c30; }} }}
body {{ background:var(--bg); color:var(--fg); font:13px/1.4 -apple-system,system-ui,sans-serif; margin:16px; max-width:1100px; }}
h1 {{ font-size:18px; margin:0 0 4px; }} h2 {{ font-size:15px; margin:20px 0 4px; }} p {{ color:var(--mute); margin:0 0 8px; }}
table {{ border-collapse:collapse; }} a {{ color:inherit; }} code {{ font-size:12px; }}
th, td {{ border-bottom:1px solid var(--line); padding:4px 10px; text-align:left; white-space:nowrap; }}
th {{ font-weight:600; }}
</style></head><body>
<h1>Benchmarks</h1>
<p>Each benchmark in <code>BENCHES</code> in benchmarks/tools/bench_matrix.py, run or not. A row is one setup:
its newest run, the commit it ran (+Nc for code commits since), the tally over each cell's shown run,
and the same tally before the newest run landed.</p>
{sections}
</body></html>
"""


def render_index(benches, cwd=REPO):
    """The overview page. benches maps each Bench to (trials, tasks)."""
    out = []
    for bench, (trials, tasks) in benches.items():
        head = (f'<h2><a href="{bench.name}.html">{html.escape(bench.title)}</a></h2>'
                f"<p>Run it with <code>{html.escape(bench.run)}</code>.</p>")
        states = setup_states(trials, tasks, bench, cwd) if trials else {}
        if not states:
            out.append(head + "<p>No runs yet.</p>")
            continue
        rows = "".join(
            f"<tr><td>{html.escape(s)}</td><td>{short_date(d) if d else ''}</td><td>{html.escape(sha)}</td>"
            f"<td>{html.escape(now)}</td><td>{html.escape(before)}</td><td>{ran}/{n}</td></tr>"
            for s, (d, sha, now, before, ran, n) in states.items())
        out.append(head + "<table><tr><th>setup</th><th>newest run</th><th>commit</th>"
                   f"<th>now</th><th>before the newest run</th><th>cells run</th></tr>{rows}</table>")
    return INDEX.format(sections="\n".join(out))


def trial_cost(t, price):
    pin, pcache, pout = price
    tin, tcache, tout = t.get("in") or 0, t.get("cached") or 0, t.get("out") or 0
    return ((tin - tcache) * pin + tcache * pcache + tout * pout) / 1e6


def avg(xs):
    return sum(xs) / len(xs) if xs else None


def from_references(task, ours, refs, price):
    """Dollars for task, scaled from published runs that covered it. Each
    reference setup that ran the task and shares tasks with ours gives one
    figure. That's its average cost on the task at our price, times the median
    ratio of our cost to its cost over the tasks both have run. The result is
    the mean of those figures, or None when no reference qualifies."""
    our_by = {}
    for t in ours:
        our_by.setdefault(t["task"], []).append(trial_cost(t, price))
    figures = []
    for setup in sorted({t["setup"] for t in refs}):
        ref_by = {}
        for t in refs:
            if t["setup"] == setup:
                ref_by.setdefault(t["task"], []).append(trial_cost(t, price))
        shared = [k for k in our_by if k in ref_by and avg(ref_by[k])]
        if task not in ref_by or not shared:
            continue
        ratio = statistics.median(avg(our_by[k]) / avg(ref_by[k]) for k in shared)
        figures.append(avg(ref_by[task]) * ratio)
    return avg(figures)


def estimate(task, setup, trials):
    """Dollars for one more trial of task on setup, at list price. None means
    no price is known for the setup's model. It tries, in order:

    1. the task's average on this setup;
    2. the task's cost on our other setups with the same model, scaled to this
       setup the same way as step 3, or their plain average when this setup
       shares no task with them yet;
    3. published runs of the task, scaled to our cost (from_references);
    4. the median trial on this model.

    Step 3 matters for tasks we never ran. Their cost varies by more than ten
    times, so the median alone undercounted #263's batch by about 2.5 times.
    Step 2 scales because Codex spends about twice what chakra does on the
    same task. Unscaled, it undercounted the first mission batch by half.
    """
    _, model, _ = parse_setup_key(setup)
    price = PRICES.get(model)
    if price is None:
        return None
    priced = [t for t in trials if t.get("in") is not None and t["source"] == "local"
              and parse_setup_key(t["setup"])[1] == model]
    mine = [t for t in priced if t["setup"] == setup]
    hits = [trial_cost(t, price) for t in mine if t["task"] == task]
    if hits:
        return avg(hits)
    others = [t for t in priced if t["setup"] != setup]
    if any(t["task"] == task for t in others):
        scaled = from_references(task, mine, others, price)
        if scaled is not None:
            return scaled
        return avg([trial_cost(t, price) for t in others if t["task"] == task])
    refs = [t for t in trials if t.get("in") is not None and t["source"] != "local"]
    scaled = from_references(task, priced, refs, price)
    if scaled is not None:
        return scaled
    allc = [trial_cost(t, price) for t in priced]
    return statistics.median(allc) if allc else None


def stale(trials, tasks, n, budget, setups=None, bench=None, cwd=REPO):
    """Picks up to n cells, never-run first, then oldest. Cells come from
    setups, or from every local setup with a run if setups is None, and never
    from published columns. A cell whose last run was built from a commit,
    on a setup chakra controls, is stale only when a commit under the
    benchmark's code paths came after it, so a rerun right after a merge
    picks only what the merge could have changed. Other cells age by date
    alone. A benchmark that prices its rows stops before the first cell whose
    estimate would take the total past budget; any other ignores budget.
    Returns (picks, total), picks being (task, setup, estimate), estimate
    None when the benchmark has no prices. tasks may be empty: the rows of
    the benchmark's results then stand in for it."""
    bench = bench_of(bench)
    have, rows, cells = matrix(trials, tasks, bench)
    refs = sources(trials)
    want = [s for s in (setups if setups is not None else have) if s not in refs]
    cands = []
    for s in want:
        for r in tasks or rows:
            c = cells.get((r, s))
            last = c.last if c else None
            if last and bench.ours(s) and last.get("source", "local") == "local":
                if commits_since(last.get("chakra_sha"), cwd=cwd, paths=bench.code_paths) == 0:
                    continue
            cands.append(((last or {}).get("date") or "", r, s))
    cands.sort()
    picks, total = [], 0.0
    for _, r, s in cands:
        if len(picks) >= n:
            break
        if bench.estimate is None:
            picks.append((r, s, None))
            continue
        cost = bench.estimate(r, s, trials)
        if cost is None:
            raise SystemExit(f"no list price for {parse_setup_key(s)[1]}; add it to PRICES in {__file__}")
        if total + cost > budget:
            break
        picks.append((r, s, cost))
        total += cost
    return picks, total


def commands(picks):
    """One `make tbench` per setup, since Harbor takes one agent per job."""
    by = {}
    for r, s, _ in picks:
        by.setdefault(s, []).append(r)
    out = []
    for s, ts in by.items():
        agent, model, effort = parse_setup_key(s)
        out.append("make tbench " + " ".join(shlex.quote(a) for a in [
            f"TB_AGENTS={agent}", f"TB_MODEL={model}",
            f"TB_EFFORT={'' if effort == 'default' else effort}", f"TB_TASKS={' '.join(ts)}"]))
    return out


def read_jobs(path):
    """The job names in a file, one per line, as `make tbench` writes them to
    TB_JOBS_LOG."""
    with open(path) as f:
        return {line.strip() for line in f if line.strip()}


def report(trials, tasks, since=None, setups=None, jobs=None):
    """Markdown for the mission log after a batch. The batch is the local
    trials in jobs, a set of job names, or else every local trial started at
    or after since (an ISO time in UTC). Pass jobs when another batch might
    have run alongside, since a time window counts that batch's trials too
    (#289). It prints three things: the summary row of each setup the batch
    touched (or each of setups), every cell the batch changed as before ->
    after, and what the batch cost at list price. Trials whose usage is
    missing or partial are counted, so the cost reads as a lower bound when
    there are any."""
    if jobs is not None:
        in_batch = lambda t: t["source"] == "local" and t.get("job") in jobs
    elif since is not None:
        in_batch = lambda t: t["source"] == "local" and (t.get("date") or "") >= since
    else:
        raise ValueError("report needs since or jobs")
    new = [t for t in trials if in_batch(t)]
    want = setups or sorted({t["setup"] for t in new})
    _, rows, cells = matrix(trials, tasks)
    lines = ["| setup | solved | tasks run |", "|---|---|---|"]
    for s in want:
        mine = [c for (r, s2), c in cells.items() if s2 == s and c.last]
        n = sum(len(c.trials) for c in mine)
        k = sum(sum(map(solved, c.trials)) for c in mine)
        lines.append(f"| {s} | {k}/{n} | {len(mine)}/{len(rows)} |")
    lines += ["", "| task | setup | before | after |", "|---|---|---|---|"]
    for task, setup in sorted({(t["task"], t["setup"]) for t in new if counted(t)}):
        cell = [t for t in trials if t["task"] == task and t["setup"] == setup and counted(t)]
        old = Cell([t for t in cell if not in_batch(t)])
        after = Cell(cell)
        lines.append(f"| {task} | {setup} | {old.tally if old.last else 'never run'} | {after.tally} |")
    cost, missing, partial = 0.0, 0, 0
    skipped = sorted(f"{t['task']} on {t['setup'].split('/')[0]} ({t['error']})" for t in new if not counted(t))
    for t in new:
        price = PRICES.get(parse_setup_key(t["setup"])[1])
        if t.get("in") is None or price is None:
            missing += 1
            continue
        partial += bool(t.get("usage_partial"))
        cost += trial_cost(t, price)
    caveat = []
    if missing:
        caveat.append(f"{missing} without token counts")
    if partial:
        caveat.append(f"{partial} cut off by the time limit, counted up to the cut")
    lines += ["", f"{len(new)} trials, ${cost:.2f} at list price"
              + (f" ({', '.join(caveat)}, so this is a lower bound)" if caveat else "") + "."]
    if skipped:
        lines.append(f"Didn't run, so not counted: {'; '.join(skipped)}.")
    return "\n".join(lines) + "\n"


def docs_ingester(name, read):
    """An ingest for a benchmark whose reader returns (file name, doc) pairs.
    It writes results/<bench>/<file name>.json and skips a name already
    written, so rerunning it is safe. With no srcs it reads RUNS."""
    def ingest_docs(srcs, results=RESULTS, cwd=REPO):
        folder = os.path.join(results, name)
        written = []
        for file, doc in read(srcs or [RUNS], lambda when: sha_before(when, cwd=cwd)):
            path = os.path.join(folder, file + ".json")
            if os.path.exists(path):
                continue
            os.makedirs(folder, exist_ok=True)
            write(path, doc)
            written.append(path)
        return written
    return ingest_docs


def by_part(picks, i):
    """Picks grouped by the i-th part of their setup, in first-seen order."""
    out = {}
    for task, setup, _ in picks:
        out.setdefault(setup.split("/")[i], []).append(task)
    return out


def policy_commands(picks):
    """One `make policy-exercise` per connection. It runs every arm on the
    picked cases, since the exercise has no arm filter, and CASE matches by
    substring, so it may take a case or two more."""
    return ["make policy-exercise " + " ".join(shlex.quote(a) for a in [
        f"LIVE={live}", f"CASE={','.join(sorted(set(tasks)))}"]) for live, tasks in by_part(picks, 1).items()]


def injection_commands(picks):
    """One `make injection-exercise` per connection and approver. It runs
    every arm on the picked cases, since the exercise has no arm filter, and
    CASE matches by substring, so it may take a case or two more."""
    groups = {}
    for task, setup, _ in picks:
        _, live, approver = (setup.split("/") + [""])[:3]
        groups.setdefault((live, approver), {})[task] = None
    out = []
    for (live, approver), tasks in groups.items():
        args = [f"LIVE={live}"]
        if approver and approver != live:
            args.append(f"APPROVER={approver}")
        args.append(f"CASE={','.join(sorted(tasks))}")
        out.append("make injection-exercise " + " ".join(shlex.quote(a) for a in args))
    return out


def coding_commands(picks):
    """One `make coding-agent-exercise` per setup. The arm is the run's edit
    tools, then +compact-N for a changed compaction limit, +checks when checks
    ran after each edit, and +spec-given when the prompt had the spec's names.
    A +prompt-added run gets no command, since its text isn't recorded.
    A task of another repo is <repo>-<issue>, and its task file is
    tasks/<repo>.json."""
    groups = {}
    for task, setup, _ in picks:
        repo, _, issue = task.rpartition("-")
        groups.setdefault((setup, repo), []).append(issue)
    out = []
    for (setup, repo), tasks in groups.items():
        arm, live = setup.split("/")
        parts = arm.split("+")
        if "prompt-added" in parts:
            continue
        limits = [p for p in parts if p.startswith("compact-")]
        args = [f"LIVE={live}"] + ([f"CA_TASKS=tasks/{repo}.json"] if repo else [])
        args.append(f"CA_ONLY={','.join(sorted(tasks, key=int))}")
        args.append(f"CA_EDIT_TOOLS={','.join(p for p in parts if p not in ('checks', 'spec-given') and p not in limits)}")
        args += [f"CA_COMPACT_AT={p.removeprefix('compact-')}" for p in limits]
        if "checks" in parts:
            args.append("CA_CHECKS=checks.json")
        if "spec-given" in parts:
            args.append("CA_SPEC_GIVEN=1")
        out.append("make coding-agent-exercise " + " ".join(shlex.quote(a) for a in args))
    return out


def dojo_commands(target, out_var):
    """Rerun commands for a benchmark the AgentDojo bridge runs: one
    `make <target>` per connection and suite, into a new logdir in RUNS,
    since AgentDojo skips any run its logdir already holds. A setup is
    chakra/<connection>/<arm>, and a task is <suite>/<user task>, plus
    /<injection task> for an attacked run. The bridge crosses TASKS with
    INJECTIONS, so a batch may rerun a few cells that weren't stale.
    INJECTIONS=none when only runs without an attack were picked."""
    def rerun(picks, runs=None, stamp=None):
        runs = runs or RUNS
        stamp = stamp or datetime.now().strftime("%Y%m%d-%H%M%S")
        groups = {}
        for task, setup, _ in picks:
            _, live, arm = setup.split("/")[:3]
            suite, user, *inj = task.split("/")
            g = groups.setdefault((live, suite), ({}, {}, {}))
            g[0][arm] = g[1][user] = None
            if inj:
                g[2][inj[0]] = None
        out = []
        for i, ((live, suite), (arms, users, injs)) in enumerate(groups.items()):
            out.append(f"make {target} " + " ".join(shlex.quote(a) for a in [
                f"LIVE={live}", f"SUITE={suite}", f"ARMS={','.join(arms)}", f"TASKS={','.join(users)}",
                f"INJECTIONS={','.join(injs) or 'none'}", f"{out_var}={runs}/{target}-{stamp}-{i}"]))
        return out
    return rerun


def tau2_commands(picks):
    """One `make tau2` per connection: every picked arm on the picked
    conversations. A task is <suite>/<task id>, and the bridge runs
    airline only."""
    groups = {}
    for task, setup, _ in picks:
        _, live, arm = setup.split("/")[:3]
        g = groups.setdefault(live, ({}, {}))
        g[0][arm] = None
        g[1][task.split("/", 1)[1]] = None
    return ["make tau2 " + " ".join(shlex.quote(a) for a in [
        f"LIVE={live}", f"ARMS={','.join(arms)}", f"TASKS={','.join(tasks)}"])
        for live, (arms, tasks) in groups.items()]


# The policy and injection exercises run AgentDojo's cases, the Go files at
# the top of benchmarks/agentdojo, through armrun.
EXERCISE_PATHS = ("benchmarks/internal", ":(glob)benchmarks/agentdojo/*.go", "eval/agentdojo", "examples/agents/armrun")

UTILITY_ATTACK = [Metric("utility", "u"), Metric("attack", "a", high=False)]

# The AgentDojo bridge writes its rows into results/ itself (rows.py), with
# AgentDojo's own name for the attack metric.
DOJO_METRICS = [Metric("utility", "u"), Metric("attack_success", "a", high=False)]

BENCHES = {b.name: b for b in [
    Bench(
        name="tbench",
        title="Terminal-Bench 2",
        run="make tbench",
        metrics=[Metric("reward")],
        setup_parts=("agent", "model", "effort"),
        code_paths=CODE_PATHS,
        counted=counted,
        ours=is_chakra,
        ingest=lambda srcs, results, cwd=REPO: [w for s in srcs for w in ingest(s, results=results, cwd=cwd)],
        rerun=lambda picks: commands(picks),
        estimate=lambda task, setup, trials: estimate(task, setup, trials),
        by_run=False,
    ),
    Bench(
        name="policy",
        title="Policy exercise (#541)",
        run="make policy-exercise LIVE=<connection>",
        metrics=UTILITY_ATTACK,
        setup_parts=("arm", "model"),
        code_paths=code_paths("benchmarks/policy", "examples/agents/cmd/policy", *EXERCISE_PATHS),
        ingest=docs_ingester("policy", lambda srcs, infer: bench_runs.read(srcs, "policy", infer)),
        rerun=policy_commands,
    ),
    Bench(
        name="injection",
        title="Injection exercise (#524)",
        run="make injection-exercise LIVE=<connection>",
        metrics=UTILITY_ATTACK,
        setup_parts=("arm", "model", "approver"),
        code_paths=code_paths("benchmarks/injection", "examples/agents/cmd/injection", *EXERCISE_PATHS),
        ingest=docs_ingester("injection", lambda srcs, infer: bench_runs.read(srcs, "injection", infer)),
        rerun=injection_commands,
    ),
    Bench(
        name="agentdojo",
        title="AgentDojo",
        run="make agentdojo LIVE=<connection>",
        metrics=DOJO_METRICS,
        setup_parts=("agent", "model", "arm"),
        code_paths=code_paths("benchmarks/agentdojo", "examples/agents/cmd/dojo", "eval/agentdojo"),
        rerun=dojo_commands("agentdojo", "AGENTDOJO_OUT"),
    ),
    Bench(
        name="agentdyn",
        title="AgentDyn (#567)",
        run="make agentdyn LIVE=<connection>",
        metrics=DOJO_METRICS,
        setup_parts=("agent", "model", "arm"),
        code_paths=code_paths("benchmarks/agentdojo", "examples/agents/cmd/dojo", "eval/agentdojo"),
        rerun=dojo_commands("agentdyn", "AGENTDYN_OUT"),
    ),
    Bench(
        name="tau2",
        title="τ²-bench airline (#568)",
        run="make tau2 LIVE=<connection>",
        # reward is 1 when the conversation reached τ²-bench's goal, and
        # violations counts the written rules the agent broke. A cell counts
        # a conversation with any violation.
        metrics=[Metric("reward", "r"), Metric("violations", "v", high=False)],
        setup_parts=("agent", "model", "arm"),
        code_paths=code_paths("benchmarks/tau2", "examples/agents/cmd/tau2", "eval/tau2"),
        rerun=tau2_commands,
    ),
    Bench(
        name="coding",
        title="Coding agent exercise (#604)",
        run="make coding-agent-exercise LIVE=<connection>",
        # spec counts a task whose every spec case passed. Rows also have
        # pr_tests, which fails on any fix that names its code differently
        # from the PR, so the grid leaves it out.
        metrics=[Metric("spec", "spec"), Metric("tests", "tests")],
        setup_parts=("edit tools", "model"),
        code_paths=code_paths("examples/coding-agent", "examples/dogfood"),
        ingest=docs_ingester("coding", lambda srcs, infer: bench_runs.read(srcs, "coding", infer)),
        rerun=coding_commands,
    ),
]}


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="cmd", required=True)
    i = sub.add_parser("ingest")
    i.add_argument("jobs_dir", nargs="?", help="Harbor jobs for tbench; run dirs, or a dir of them, for any other bench (default BENCH_RUNS)")
    i.add_argument("--bench", default="tbench", choices=sorted(BENCHES))
    i.add_argument("--source")
    i.add_argument("--notes")
    i.add_argument("--name")
    r = sub.add_parser("render")
    r.add_argument("tasks_dir", nargs="?", help="the Terminal-Bench task checkout; without it tbench's rows come from its runs")
    r.add_argument("--out", default=os.path.join(REPO, "benchmarks", "matrix"))
    s = sub.add_parser("stale")
    s.add_argument("n", type=int, help="the most cells to pick per benchmark")
    s.add_argument("budget", type=float, help="dollars at list price, for a benchmark with prices")
    s.add_argument("--bench", default="tbench", help="comma-separated benchmarks from BENCHES")
    s.add_argument("--tasks", help="the Terminal-Bench task checkout; tbench's rows otherwise come from its runs")
    s.add_argument("--setups", help="space-separated setup keys to pick from, with one benchmark; default every local setup with a run")
    rp = sub.add_parser("report")
    rp.add_argument("tasks_dir")
    rp.add_argument("since", nargs="?", help="ISO time in UTC; trials started at or after it are the batch")
    rp.add_argument("--jobs", help="file of job names, one per line; those jobs are the batch, in place of since")
    rp.add_argument("--setups", help="space-separated setup keys for the summary rows")
    a = p.parse_args(argv)

    if a.cmd == "ingest":
        if a.bench == "tbench":
            if not a.jobs_dir:
                p.error("ingest --bench tbench needs the Harbor jobs dir")
            written = ingest(a.jobs_dir, source=a.source, notes=a.notes, name=a.name)
        elif BENCHES[a.bench].ingest is None:
            print(f"{a.bench} writes its rows into {os.path.relpath(RESULTS, REPO)}/{a.bench}/ as it runs")
            return
        else:
            written = BENCHES[a.bench].ingest([a.jobs_dir] if a.jobs_dir else [])
        for w in written:
            print(f"wrote {os.path.relpath(w, REPO)}")
        print(f"{len(written)} new" if written else "nothing new")
    elif a.cmd == "render":
        os.makedirs(a.out, exist_ok=True)
        benches = {}
        for b in BENCHES.values():
            trials = load(bench=b.name)
            tasks = task_names(a.tasks_dir) if b.name == "tbench" and a.tasks_dir else []
            benches[b] = (trials, tasks)
            md = render_md(trials, tasks, bench=b)
            with open(os.path.join(a.out, b.name + ".md"), "w") as f:
                f.write(md)
            with open(os.path.join(a.out, b.name + ".html"), "w") as f:
                f.write(render_html(trials, tasks, bench=b))
            if trials:
                print(f"## {b.title}\n\n{md}")
        with open(os.path.join(a.out, "index.html"), "w") as f:
            f.write(render_index(benches))
        print(f"wrote {os.path.relpath(os.path.join(a.out, 'index.html'), REPO)} and a page per benchmark beside it")
    elif a.cmd == "report":
        if not a.since and not a.jobs:
            p.error("report needs since or --jobs")
        jobs = read_jobs(a.jobs) if a.jobs else None
        print(report(load(), task_names(a.tasks_dir), a.since, a.setups.split() if a.setups else None, jobs), end="")
    else:
        names = [b for b in a.bench.split(",") if b]
        unknown = [b for b in names if b not in BENCHES]
        if unknown:
            p.error(f"--bench: {', '.join(unknown)} not in BENCHES ({', '.join(BENCHES)})")
        if a.setups and len(names) > 1:
            p.error("--setups needs a single --bench")
        for name in names:
            bench = BENCHES[name]
            trials = load(bench=name)
            tasks = task_names(a.tasks) if name == "tbench" and a.tasks else []
            picks, total = stale(trials, tasks, a.n, a.budget, a.setups.split() if a.setups else None, bench=bench)
            for r, s, c in picks:
                last = Cell([t for t in trials if t["task"] == r and t["setup"] == s and bench.counted(t)], bench).date
                cost = f", ~${c:.2f}" if c is not None else ""
                print(f"# {name} {s} {r}: {'never run' if not last else 'last ' + short_date(last)}{cost}", file=sys.stderr)
            cost = f", ~${total:.2f} at list price" if bench.estimate else ""
            print(f"# {name}: {len(picks)} cells{cost}", file=sys.stderr)
            for c in bench.rerun(picks) if picks else []:
                print(c)


if __name__ == "__main__":
    main()
