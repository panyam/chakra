# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- Six feature missions are active: #604 coding agent, #605 UI builder, #606 screen agent, #623 voice agent, #632 work agent, #711 attach (terminal, browser and phone on one live session). Each is worked in its own session and worktree. Mission #337 is paused, and #607's benchmarks are parked.
- #711 has 4 of 13 tickets closed. Next: #702 and #703, then #704. `make attach-exercise` last ran on 2026-12-28 at d3c54453. 1 of 6 steps pass until #704 gives agentchat `--connect`, and all 6 pass with `ATTACH_CLIENTS=go`.
- #604 has 3 of 19 tickets closed. Next: #687, then #699. `make coding-agent-exercise LIVE=deepseek` last ran on 2026-12-28 at 150 steps (21/34 checks, gpt-5.5 28/34).
- `make dev` runs every demo with live reload at http://localhost:8088/ (`docs/DEV_LOOP.md`).
- Docsite follow-up: #674. mcpkit follow-up: panyam/mcpkit#1816.
- This run: PRs 712, 713, 714 and 715 merged and closed #701, #5, #705 and #700. Dropped the lines on goapplib#386, s3gen#13 and devloop#143, all closed.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #565, #579, #696 and #697 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run. `OPENAI_API_KEY` works, and #690's gpt-5.5 runs used it.
- Every session's qwen3-4b live runs share one llama-server on :8092. Don't stop a server another session's run is using. `make llm-serve MODEL=qwen3-4b` starts it with 32k-token slots, and leaves a running one alone.
- `gh pr merge --delete-branch` run from the main checkout also removes the PR's worktree, and any gitignored run output inside it. Point `TAU2_OUT` and other run folders outside the worktree, or copy them out before merging.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-28 (local:~/newstack/chakra/main)
- **Ticket**: none in flight here.
- **Why**: the retriage moved work from benchmarks to five feature missions (#604, #605, #606, #623, #632). #711 came later, from using agentweb by hand.
- **Where it stopped**: `server/` is a module of its own, and agentchat and agentweb share one builder (`surfaces.BuildApp`). The next release note must say that the generated package moved from `surfaces/web` to `server` (PR 712), and that the JSON of task, approval and server-status events changed (PR 713). The saved τ²-bench conversations of #568 and #595 sit, gitignored, in `benchmarks/tau2/bridge/tau2-runs/{gpt,qwen,595-gpt,595-qwen}` here, and `make tau2-rejudge TAU2_OUT=<one of them>` re-judges them.
- **Next action**: #702 and #703, one PR each. For the other missions, #611, #616, #624 or #635, one per worktree, and #687 or #699 for #604.
- **Open questions**:
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `CLAUDE.md` is at 9,962 characters, against a cap of 10,000 and an aim of 6,000. Which sections should move to docs?
