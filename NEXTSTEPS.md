# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #487 (`mission_mcp_matrix`) is at 2/7. Next ready: #490. `make mcp-matrix` at ccb1a89 passes all three rows on stub and gemini-flash-lite. Haiku could not run because the Anthropic key is invalid.
- Mission #337 is paused. #471 holds parked work, and #481 is its next ready ticket.
- #438 (rented GPU through iplane): the live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: PR 501 merged (#489, tool results carry images and audio as `agent.Part`, and resource links as text). Dropped feat/tool-result-media. Earlier: PR 500 (#496) and PR 499 (#493, #494, #495).

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key started returning `invalid x-api-key` on 2026-12-05 and needs replacing.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-05 (local:~/newstack/chakra/main)
- **Ticket**: mission #487. Next ready ticket is #490.
- **Why**: chakra becomes the harness that shows models using what mcpkit ships, one feature per row and one model per column.
- **Where it stopped**: `examples/mcp-matrix` has three rows: `tool-call/text`, `tool-result/image` and `tool-result/resource-link`. `Case.Delivered` checks what the model actually received.
- **Next action**: start #490. Fold in the matrix fix logged on #487: `reason` in `examples/mcp-matrix/matrix.go` should check `TurnErr` before the scores, so an auth error stops reading as "never called get_code".
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off.
