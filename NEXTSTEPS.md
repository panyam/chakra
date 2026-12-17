# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — no active mission. Next: run `retriage` to pick one. #471 holds parked work, and #3 is its next ready ticket.
- Mission #337 is paused.
- #508 waits on panyam/mcpkit#1766 for the mcp-matrix `skills/list-changed` row. Another session is building #1766. Once mcpkit tags it, bump the pins and do #508's checklist.
- This run: PR 521 (#517, Go 1.27.5 and x/net v0.64.0, with six exec process tests fixed) and PR 523 (#506, `/add-dir`) merged. #522 filed on #471 for lsp, agentsmd and the approval-UI option. Dropped the #438 line (closed).

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468 and #508 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505).
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-16 (local:~/newstack/chakra/main)
- **Ticket**: none. No mission is active. #517 and #506 closed this run, off-mission.
- **Why**: the next session picks a mission before taking tickets.
- **Where it stopped**: `make mcp-matrix` has twelve rows, one per MCP feature, on stub and gemini-flash-lite, each on both wires. Haiku waits on the Anthropic key (#505, parked).
- **Next action**: run `retriage` to choose the next active mission. An MCP Apps mission seeded from #87 is one candidate, once `surfaces/web` renders `ui://` views.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off.
