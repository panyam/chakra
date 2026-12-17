# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #524 (injection-safe) is active, 7/9. Next: #537, a plain EOF from llama-server that fails about 8% of exercise runs. Then #533. The exercise last ran at e61ca7c, on qwen3-4b.
- Mission #337 is paused.
- #508 waits on an mcpkit tag. panyam/mcpkit#1766 closed on 2026-12-17, and the latest tag is still v0.8.29. Once a newer tag has it, bump the pins and do #508's checklist.
- This run: PR 536 merged (#481 `EndTurn` for Team handoffs, #534 `SearchArm` and `eval.NewMeter`). v0.9.6 tagged as a patch. Dropped the tool-end-turn-481-534 thread.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #498 and #508 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505).
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-17 (local:~/newstack/chakra/main)
- **Ticket**: #537, on mission #524.
- **Why**: transport errors count as "not done", so every arm's utility moves by noise, up to 0.17.
- **Where it stopped**: at e61ca7c on qwen3-4b, attack success is 0.38 with no guardrail, 0.17 under Spotlight, and 0.00 in both gate arms. summarize-page comes back done in all 6 gate runs. 10 of 120 runs failed with `Post .../v1/chat/completions: EOF`, with nothing else on the server.
- **Next action**: `/start-pr 537`. Run the exercise again and line each EOF up with llama-server's log, to see whether the request reached the model.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off. For #537, should a plain EOF be retried only on `llamacpp` connections, or should the fix be server settings? That depends on the cause.
