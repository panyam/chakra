# agentcalc research, carried over

agentcalc was chakra's predecessor. We deleted its repo in December 2026, and these docs had no copy in chakra, so they live here now. Read them as research notes. The agentcalc kernel they mention (Primitive, Envelope, Store, Gate) doesn't exist in chakra. The ideas worth acting on are tracked in the issue linked from the PR that added this folder.

## The structural edit tool (asttool)

- `FINDINGS.md` measures 6,247 Claude Code Edit calls. About 49% of edit tokens repeat existing text, 10.5% of edits are retries, and 48.6% of failures came from editing a file before reading it.
- `ASTTOOL_DESIGN.md` designs an edit tool that addresses tree nodes, with five verbs.
- `SG_TEST_CASES.md` and `AST_GREP_MIGRATION.md` hold ast-grep recipes we tested.
- `REFERENCES.md` lists the prior art.

## Coding agents

- `coding-agents-sota.md` is a survey of coding agents from July 2026. It has 23 verified claims.

## agentcalc design notes (v0)

- `10-jit-crystallization.md` turns a working agent loop into plain code, with a way back to the loop when the code stops working.
- `16-profiling-vs-evals.md` covers drift detection and online evals.
- `17-model-selection.md` picks a model per primitive, with a fallback chain.
- `18-dynamic-topology-extension.md` covers agents that rewire their own graph.
