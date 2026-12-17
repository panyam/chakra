# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #524 (injection-safe) is active, 0/6. Next: #525 builds `make injection-exercise`. Its exercise has never run.
- Mission #337 is paused.
- #508 waits on panyam/mcpkit#1766 for the mcp-matrix `skills/list-changed` row. Another session is building #1766. Once mcpkit tags it, bump the pins and do #508's checklist.
- This run: PR 521 (#517) and PR 523 (#506) merged. Retriage started #524 and filed #525 and #526. #30 went to P1. #31, #32 and #83 went to P2 on #524. #3, #481 and #522 were unlinked from #471.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #498 and #508 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505).
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-16 (local:~/newstack/chakra/main)
- **Ticket**: #525, the first ticket of mission #524.
- **Why**: the mission needs its exercise before any guardrail work, so its output can pick the next tickets.
- **Where it stopped**: `make mcp-matrix` has twelve rows, one per MCP feature, on stub and gemini-flash-lite, each on both wires. Haiku waits on the Anthropic key (#505, parked).
- **Next action**: `/start-pr 525`. Model the target on `make exercise-agents` and its `LIVE=<connection>`.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off.
