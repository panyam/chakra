# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #487 (`mission_mcp_matrix`) is at 8/9. Every listed feature has a row. #505 is the last ticket, and #3 moved to #471. `make mcp-matrix LIVE=gemini-flash-lite WIRE="stateless legacy"` at 4f0a851 passes all twelve rows on all four columns. qwen3-4b (local llama.cpp, see the matrix README) passed 6/10 at e5f7cbc. Each failure has a recorded "this model can't" on #487.
- Mission #337 is paused. #471 holds parked work, and #481 is its next ready ticket.
- #438 (rented GPU through iplane): the live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: PR 510 merged (#2, large media offloaded and fetched back by `part=N`). PR 512 merged (#511, P0: three bundle chunks the deps bump left uncommitted broke web e2e on main). #2's file-path mode moved to #3. Dropped feat/binary-offload and fix/web-e2e.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505).
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-06 (local:~/newstack/chakra/main)
- **Ticket**: mission #487. #505 is the last ticket.
- **Why**: chakra becomes the harness that shows models using what mcpkit ships, one feature per row and one model per column.
- **Where it stopped**: `examples/mcp-matrix` has twelve rows, one per feature #487 listed. Each run starts a `host.App`, and `WIRE=` gives a column per MCP wire. A fixture's `Files` become the host's one workspace root.
- **Next action**: ask whether #2 and #3 (large and binary results) still belong on #487, since every row now exists. If not, move them. The mission still needs a third live column. That means haiku, which waits on a new Anthropic key (#505).
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off.
