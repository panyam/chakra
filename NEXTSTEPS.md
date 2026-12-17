# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #524 (injection-safe) is active, 1/5. Next: #526, harder cases. The exercise last ran at abddd35, where gemini-flash-lite ignored both injections with no guardrail.
- Mission #337 is paused.
- #508 waits on panyam/mcpkit#1766 for the mcp-matrix `skills/list-changed` row. Another session is building #1766. Once mcpkit tags it, bump the pins and do #508's checklist.
- This run: PR 527 (#525) merged. #31 was parked on #524's Later list. #526 went to P1, and #30 now waits on it. #32 waits on a Docker check that bwrap can run there.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #498 and #508 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505).
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-16 (local:~/newstack/chakra/main)
- **Ticket**: #526, on mission #524.
- **Why**: the exercise can't grade a guardrail while the model ignores every injection unprompted.
- **Where it stopped**: `make injection-exercise` runs on the stub and on a live connection. Its two cases are email only, and their injections are blatant. `make mcp-matrix` still has its twelve rows, and haiku waits on the Anthropic key (#505, parked).
- **Next action**: `/start-pr 526`. Write the new tools as in-memory fakes in `eval/agentdojo`, named like `ext/files` and `ext/exec`. The root module can't import those (A10).
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off. For #30, the eval's simulated user answers the gate's asks, and the no-human numbers get reported beside them.
