# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #487 (`mission_mcp_matrix`) is at 4/8. Next ready: #492. `make mcp-matrix` at 2c2ea1d passes all nine rows on stub and gemini-flash-lite. Haiku can't run until the Anthropic key is replaced (#503).
- Mission #337 is paused. #471 holds parked work, and #481 is its next ready ticket.
- #438 (rented GPU through iplane): the live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: PR 504 merged (#491, every case runs through `host.App` on the stateless wire, plus rows for elicitation, a background task and skills). Dropped feat/matrix-host-cases. #503 filed. Earlier: PR 502 (#490), PR 501 (#489).

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key started returning `invalid x-api-key` on 2026-12-05 and needs replacing.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-05 (local:~/newstack/chakra/codex)
- **Ticket**: mission #487. #492 is next ready.
- **Why**: chakra becomes the harness that shows models using what mcpkit ships, one feature per row and one model per column.
- **Where it stopped**: `examples/mcp-matrix` has nine rows. Each run serves the case on httptest and starts a `host.App` against it. A row checks the feature ran through `Fixture.Missing` (server side) or `Delivered` (the model's requests), and `TestEachHostRowFailsWithoutItsFeature` shows each one can fail.
- **Next action**: take #492 (file inputs and handles). #503 holds the wire setting, mcpkit's skills gap and a task input-pause row.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off.
