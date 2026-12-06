# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #487 (`mission_mcp_matrix`) is at 3/8. #491 is in PR #504 (feat/matrix-host-cases, another session). Then #492. `make mcp-matrix` at f6992e4 passes all five rows on stub and gemini-flash-lite. Haiku can't run until the Anthropic key is replaced (#503).
- Mission #337 is paused. #471 holds parked work, and #481 is its next ready ticket.
- #438 (rented GPU through iplane): the live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: PR 502 merged (#490, `list_resources`, `read_resource`, `list_prompts`, `get_prompt` through `agent.WithResourceTools`). Dropped feat/resource-tools. Earlier: PR 501 (#489).

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key started returning `invalid x-api-key` on 2026-12-05 and needs replacing.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-05 (local:~/newstack/chakra/main)
- **Ticket**: mission #487. #491 is in PR #504. #492 is next ready after it.
- **Why**: chakra becomes the harness that shows models using what mcpkit ships, one feature per row and one model per column.
- **Where it stopped**: `examples/mcp-matrix` has five rows, adding `resource/read` and `prompt/get`. A cell shows a failed model call's error, shortened by `shortErr`. PR #504 reworks the runner to go through `host.App`.
- **Next action**: after #504 merges, run `make mcp-matrix` and take #492. Don't start #491, since PR #504 covers it.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off.
