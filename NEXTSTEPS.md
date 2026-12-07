# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — no active mission. #487 (MCP matrix) closed 8/8 at 4f0a851, all twelve rows passing. Next: run `retriage` to pick the next mission. #471 holds #3 as its next ready ticket.
- Mission #337 is paused. #471 holds parked work, and #481 is its next ready ticket.
- #438 (rented GPU through iplane): the live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: PR 510 (#2) and PR 512 (#511) merged. #3 moved to #471. #505 and #87 parked in #471's Later list. #487 closed.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505).
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-06 (local:~/newstack/chakra/main)
- **Ticket**: none. #487 closed, and no mission is active.
- **Why**: the next session picks a mission before taking tickets.
- **Where it stopped**: `make mcp-matrix` has twelve rows, one per MCP feature, on stub and gemini-flash-lite, each on both wires. Haiku waits on the Anthropic key (#505, parked).
- **Next action**: run `retriage` to choose the next active mission. An MCP Apps mission seeded from #87 is one candidate, once `surfaces/web` renders `ui://` views.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off.
