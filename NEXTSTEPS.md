# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #487 (`mission_mcp_matrix`) is at 1/7. Next ready: #489. `make mcp-matrix` passed at e4f4b4e on stub, gemini-flash-lite and haiku.
- Mission #337 is paused. #471 holds parked work, and #481 is its next ready ticket.
- #438 (rented GPU through iplane): the live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: PR 497 (#488) merged and added `make mcp-matrix`. Earlier: retriage started #487, #473 closed, v0.7.0 released.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-04 (local:~/newstack/chakra/codex)
- **Ticket**: mission #487. Next ready ticket is #489.
- **Why**: chakra becomes the harness that shows models using what mcpkit ships, one feature per row and one model per column.
- **Where it stopped**: PR 497 added `examples/mcp-matrix` with one case, `tool-call/text`. A new case is a function in `cases.go` (see its README).
- **Next action**: start #489. Its matrix cases are a tool returning an image and a tool returning a resource link.
- **Open questions**: #489 needs content parts on `agent.Message`. Settle the shape against A2 and A9 before coding it.
