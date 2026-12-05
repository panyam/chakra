# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #487 (`mission_mcp_matrix`) is active at 0/7. Next ready: #488, which adds `make mcp-matrix`. The exercise has not run yet.
- Mission #337 is paused. #471 holds parked work, and #481 is its next ready ticket.
- #438 (rented GPU through iplane): the live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: retriage started #487 with tickets #488 to #492, and moved #2 and #3 onto it. Earlier: #473 closed, v0.7.0 released, jaala moved to v0.7.0.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-04 (local:~/newstack/chakra/codex)
- **Ticket**: mission #487. Next ready ticket is #488.
- **Why**: chakra becomes the harness that shows models using what mcpkit ships, one feature per row and one model per column.
- **Where it stopped**: v0.7.0 is tagged and released, and the quickstart passed against it. PR 483 moved the quickstart check to `release: published`, since a 15-tag push fires no push event. jaala requires v0.7.0 since jaala PR 601.
- **Next action**: start #488. Build `examples/mcp-matrix` on `eval.Suite` with one plain tool-call case, and add `make mcp-matrix`.
- **Open questions**: #489 needs content parts on `agent.Message`. Settle the shape against A2 and A9 before coding it.
