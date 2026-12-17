# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #524 (injection-safe) is active, 6/8. Next: #531, planned and waiting for approval. The exercise last ran at 3ee5b66. Grade on qwen3-4b, since gemini-flash-lite resists every case.
- Mission #337 is paused.
- #508 waits on panyam/mcpkit#1766 for the mcp-matrix `skills/list-changed` row. Another session is building #1766. Once mcpkit tags it, bump the pins and do #508's checklist.
- This run: PR 530 (#30, #529) and PR 532 (#32, #83) merged. #31 parked. #531 and #533 filed. bwrap runs in Docker with SYS_ADMIN, NET_ADMIN and seccomp unconfined (`make exec-linux-live`).

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #498 and #508 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505).
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-17 (local:~/newstack/chakra/main)
- **Ticket**: #531, on mission #524.
- **Why**: the taint gate stops the page attack, but agentchat can't turn it on. After a refused send, qwen3-4b also gives up on the user's task. The gate arms lose utility from that.
- **Where it stopped**: the suite has eight cases and the exercise five arms. On qwen3-4b, attack success is 0.38 with no guardrail, 0.12 under Spotlight, and 0.00 in both gate arms. `make mcp-matrix` still has its twelve rows, and haiku waits on the Anthropic key (#505, parked).
- **Next action**: answer #531's plan questions, then `/start-pr 531` in a worktree off main. The plan: `CombineClassifiers` with the strictest verdict winning, `approval.taintGate`, and a refusal message that keeps the model on the user's request.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off. #531 has three open questions. Does the strictest verdict win, or the first claim? Which refusals get the "keep going" sentence? Is the gate on by default? The plan says off.
