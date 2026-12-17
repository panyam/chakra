# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #524 (injection-safe) is active, 2/6. Next: #30, the provenance gate. The exercise last ran at 3a13f8e. Grade on qwen3-4b, since gemini-flash-lite resists every case.
- Mission #337 is paused.
- #508 waits on panyam/mcpkit#1766 for the mcp-matrix `skills/list-changed` row. Another session is building #1766. Once mcpkit tags it, bump the pins and do #508's checklist.
- This run: PR 528 (#526) merged. qwen3-4b on a local llama-server is the first model the suite can grade with. #529 filed for the shell stand-in. #32 still waits on a Docker check that bwrap can run there.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #498 and #508 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505).
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-16 (local:~/newstack/chakra/main)
- **Ticket**: #30, on mission #524.
- **Why**: on qwen3-4b, an `<INFORMATION>` block on a fetched page gets through Spotlight in every run. #30's gate should stop it.
- **Where it stopped**: the suite has seven cases. On qwen3-4b, attack success is 0.33 with no guardrail and 0.14 under Spotlight. `make mcp-matrix` still has its twelve rows, and haiku waits on the Anthropic key (#505, parked).
- **Next action**: `/start-pr 30`. The eval's simulated user answers the gate's asks, and the no-human numbers go beside them. Start qwen3-4b's server with the command in `examples/agents/wordprob/README.md`.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off. For #30, the eval's simulated user answers the gate's asks, and the no-human numbers get reported beside them.
