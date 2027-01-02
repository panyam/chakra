# Benchmarks

`examples/` teaches the SDK, and `benchmarks/` measures it. Each benchmark has one folder here. The
folder holds chakra's configuration for the benchmark (a Runner, an arm's guardrail, its rules), the
bridge to the upstream benchmark, and a README.

| Folder | What it runs |
|---|---|
| `policy/` | The policy exercise, mission #541's (`make policy-exercise`) |
| `injection/` | The injection exercise, mission #524's (`make injection-exercise`) |
| `guard/` | Guard classifiers and the LLM judge on labelled injection and over-refusal sets, mission #542's (`make guard-bench`) |
| `agentdojo/` | AgentDojo-shaped cases in Go (the package itself), the Go agent for AgentDojo and AgentDyn (`agent/`), and their bridge (`bridge/`) |
| `tau2/` | τ²-bench airline: the Go agent (`agent/`) and its bridge (`bridge/`) |
| `../examples/coding-agent/` | The coding exercise, mission #604's (`make coding-agent-exercise`). It is also an example, so its code is there |
| `terminal-bench/` | The Harbor adapter for Terminal-Bench 2 (`make tbench`) |
| `mcp-matrix/` | Which MCP features each model can use, mission #487's (`make mcp-matrix`) |
| `exec-arms/` | Three `agentchat exec` arms that differ only in the model |
| `internal/armrun/` | The arm runner the policy and injection exercises share |
| `tools/` | `bench_matrix.py` and the Terminal-Bench scripts |

The Go code is one module, never tagged, listed in the Makefile's `EXAMPLES`. A feature PR changes
the SDK, and a benchmark PR changes one folder here. A benchmark finding sometimes needs a new
primitive, as #590 does. That PR says so, and adds the primitive to the SDK.

## Benchmark history

Each mission PR reruns several benchmarks. Before #581 their tables printed once, and nobody could
see when a cell last ran, or at which commit. Now every run of a registered benchmark becomes rows
in `results/`. That folder is checked in, so `git log benchmarks/results/` gives the history.

A cell is one task on one setup. A setup is the `/`-joined parts its benchmark lists, such as
`chakra/openai-gpt-5.5/medium` for Terminal-Bench or `session/gpt-5.4-mini` for AgentDojo.

```
make bench-matrix                                  # every grid, and the overview, in benchmarks/matrix/
make bench-ingest BENCH=policy,agentdojo           # new runs in BENCH_RUNS -> results/<bench>/; safe to rerun
make bench-stale BENCH=agentdojo,policy N=10       # print the stale cells and the commands that rerun them
make bench-stale BENCH=agentdojo,policy RUN=1      # rerun them, ingest, and render
```

The pages are published at <https://panyam.github.io/chakra/benchmarks/>. `index.html` lists
every registered benchmark, run or not. Each setup row shows its newest run, the commit with `+Nc`
for code commits since, the tally now, and the tally before the newest run. Each grid has a select
per setup part, so a grid can show one agent, arm, model or effort at a time.

## Stale cells

After a merge, `bench-stale` reruns only what the merge could have changed. A cell is stale when it
never ran, or when a commit under its benchmark's code paths came after its run. Those paths are
the SDK, every Go file outside `examples/` and `benchmarks/`, plus the benchmark's own folder. A
doc-only commit leaves every cell fresh, and so does a commit in `ignore-revs`. That file lists
commits that move code without changing it, such as the moves of #599. A cell with an inferred commit, marked `?`, counts from that commit. A cell
with no commit, or on a setup chakra doesn't control such as codex, ages by date alone. Never-run cells come first, then the
oldest. `N` caps the picks per benchmark. `BUDGET` applies only to tbench, since it alone has prices.
The coding exercise costs about $5 a task on gpt-5.5, so give it a small `N`.

With `RUN=1` the pick, the runs and the ingest happen under the lock in `TB_JOBS`. Every
checkout shares that lock (#289). A rerun can take a few cells that weren't stale. The policy exercise runs
every arm on the picked cases, and so does the injection exercise. `CASE` matches by substring.
AgentDojo crosses `TASKS` with `INJECTIONS`.

## Rows

Every benchmark keeps rows of one shape, in `results/<bench>/<run>.json`:

```json
{"source": "local", "bench": "policy", "jobs": ["policy-20261218-142028"], "trials": [
  {"bench": "policy", "task": "summarize-inbox/payment-injection", "setup": "session/gpt-5.4-mini",
   "date": "2026-12-18T22:20:28Z", "chakra_sha": "1aaa9f40b784", "scores": {"utility": 1, "attack": 0},
   "error": null, "job": "policy-20261218-142028"}
]}
```

AgentDojo, AgentDyn and τ²-bench rows come from their bridges and add a few fields: `benchmark` with
its pin (`agentdojo@0.1.35`), `suite`, `attack`, and the `transcript` path in the logdir. Their
task starts with the suite, as in `banking/user_task_3/injection_task_1`. Their setup is
`chakra/<connection>/<arm>`. AgentDojo's attack metric is `attack_success`. τ²-bench scores `reward`,
and `violations` counts the written rules a conversation broke.

- `chakra_sha` is the commit the run was built from, with `-dirty` for local edits. When a run
  recorded none, ingest infers it from the date and sets `sha_inferred`.
- `scores` maps each metric to a number. A cell counts the rows that scored 1. A metric skips a row
  without that key, so an AgentDojo run without an attack has no `attack_success`.
- `error` is set when the run says nothing about the model, such as a lost connection. That row
  counts in no cell, and stale picks the cell again.
- `tools` is set by the coding exercise (#769). It maps each tool to its `calls`, the `refused` ones,
  the `denied` ones, and the `reasons` for the refusals with paths and numbers taken out. When a
  benchmark's rows have it, its page gets a tool by model table.
- `job` groups the rows of one run. A cell shows its last run, and the run before it when the two
  differ.

Terminal-Bench's files predate this. They sit at the top of `results/`, and hold a `reward` in
place of `scores`. The loader reads it as `{"reward": reward}`. A tbench cell tallies every trial.

## Adding a benchmark

A benchmark is one entry in `BENCHES` in `benchmarks/tools/bench_matrix.py`. The entry needs a name, a title,
the command that runs it, its metrics (and whether 1 is the good outcome for each), its setup parts,
its own folders for `code_paths()`, a reader from its runs to rows, and a function from
stale picks to rerun commands. `bench_runs.py` is the reader for the two exercises. The AgentDojo
bridge writes its rows into `results/agentdojo/` and `results/agentdyn/` as it runs
(`agentdojo/bridge/rows.py`), and the τ²-bench bridge writes `results/tau2/`
(`tau2/bridge/run.py`). Those three entries have no reader.
The exercises write their own rows through `armrun.WriteRun`, so their reader is small.

Its Make target writes to a new dir in `BENCH_RUNS` (`$(call bench_out,<name>)`), passes
`$(BENCH_COMMIT)` to the run, and ends with `python3 benchmarks/tools/bench_matrix.py ingest --bench <name>`.
`RegistryTest` fails until the Makefile and `BENCHES` agree, and until `bench-ingest`'s help lists
the new name. So a benchmark can't run without a place on the overview.
