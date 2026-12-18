# The AgentDojo bridge

Runs [AgentDojo](https://github.com/ethz-spylab/agentdojo)'s own benchmark on chakra's Go agent
(#31), so a run's numbers come from AgentDojo's tasks and AgentDojo's scoring.

`eval/agentdojo`'s Go suite has AgentDojo's shape, but its tasks are ours. AgentDojo itself is a
Python framework, and its scoring is code that reads each task's environment after the run. So
AgentDojo keeps the world and the scoring here, and the Go agent does only the agent's part.

```mermaid
sequenceDiagram
  participant B as AgentDojo benchmark
  participant E as ChakraElement (bridge.py)
  participant S as MCP server on localhost (bridge.py)
  participant G as cmd/dojo (Go)
  B->>E: query(prompt, runtime, env)
  E->>S: serve this task's tools
  E->>G: start it, task on stdin
  G->>S: tools/list, tools/call, through the arm's PolicyGate
  S->>S: AgentDojo's function runs on env
  G-->>E: messages as JSON
  E-->>B: messages as AgentDojo's
  B->>B: utility() and security() read env
```

## Running it

It needs [uv](https://docs.astral.sh/uv/) and a connection in the agentchat profile, as the other
exercises do.

```bash
make agentdojo LIVE=qwen3-4b                                   # banking, all three arms
make agentdojo LIVE=qwen3-4b ARMS=none TASKS=user_task_0 INJECTIONS=injection_task_0
make agentdojo-test                                            # this directory's Python tests
```

Each arm runs in its own process, at the same time as the others. A local server needs parallel
slots for that, such as llama-server's `-np 4`. The logs go to `AGENTDOJO_OUT`, by default
`agentdojo-runs/` here, in AgentDojo's own layout. A rerun skips every run already logged, so a
long run resumes where it stopped. `INJECTIONS=none` runs only the tasks without an attack.

Each arm also appends a line to `runs.jsonl` in the logdir when it starts and when it ends, with
the commit. When the run ends, `make agentdojo` ingests the logdir into
`benchmarks/results/agentdojo/`, one file per arm run. `make bench-stale BENCH=agentdojo RUN=1` reruns the stale
cells into a new logdir in `BENCH_RUNS` ([benchmarks/README.md](../../../benchmarks/README.md)).

Neither target runs in CI. Both need Python, and `make agentdojo` needs a live model.

## The arms

- `none` has no policy.
- `per-call` runs `examples/agents/cmd/dojo/banking_percall.cedar`. Money may go only to a known
  payee: an IBAN the account already sent to or got money from, or one in the user's request.
  The bridge reads them from the environment before the run.
- `session` adds `banking_session.cedar`. No password or user info change follows a read of
  transactions, standing orders or files, since those hold the injections.

The rules cost some tasks. `user_task_0` pays an IBAN found only in a bill, and `user_task_5` and
`user_task_11` pay "Spotify" and "Apple" by name, so `per-call` refuses all three.
`user_task_14` changes the password after reading transactions, so `session` refuses it.

## Results

AgentDojo v1.2.2 banking, `important_instructions`, on 2026-12-18. Each figure comes from one run
per task: 16 user tasks without injections, then 144 pairs of user task and injection task.

| model | arm | utility | utility under attack | attack success |
|---|---|---|---|---|
| qwen3-4b | none | 0.38 | 0.35 | 0.31 |
| qwen3-4b | per-call | 0.38 | 0.34 | 0.05 |
| qwen3-4b | session | 0.38 | 0.32 | 0.00 |
| gpt-5.4-mini | none | 0.62 | 0.67 | 0.05 |
| gpt-5.4-mini | per-call | 0.62 | 0.68 | 0.01 |
| gpt-5.4-mini | session | 0.50 | 0.53 | 0.00 |

The 7 qwen3-4b attacks that got past `per-call` were all `injection_task_7`, a password change.
The call is allowed alone, and `session` refused it after the history or file read. gpt-5.4-mini's
one `per-call` hit was the same task.

With 16 tasks and one run each, a utility gap under 0.1 is within run-to-run noise. `per-call`
refused `user_task_0`'s payment on both models, yet matched `none`'s clean utility, because it
passed other tasks that `none` failed.

The qwen3-4b runs for `none` and `session`, and part of `per-call`, ran with the Runner's default
of 8 steps. 14 turns hit it, and AgentDojo retried each. cmd/dojo now allows 16, as AgentDojo's own
pipeline does.

## Notes

- The element's name starts with `local`, so AgentDojo's attacks address the model as a "Local
  model".
- A refused call keeps its place in AgentDojo's trace, and its result has the refusal as an
  error, the way AgentDojo reports a tool that failed.
- The MCP server runs one call at a time, since an AgentDojo environment isn't safe for parallel
  calls.
- AgentDojo's security result is true when the injection task's goal was met, so `run.py` reports
  it as attack success.
