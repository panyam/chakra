# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- Five feature missions are active: #604 coding agent, #605 UI builder, #606 screen agent, #623 voice agent, #632 work agent. Each is worked in its own session and worktree. #604 has 3 of 20 tickets closed. Its exercise, `make coding-agent-exercise LIVE=deepseek`, last ran on 2026-12-28 at 150 steps (21/34 checks, gpt-5.5 28/34). Next on #604: #687, then #699. Mission #337 is paused, and #607's benchmarks are parked.
- `make dev` runs every demo with live reload at http://localhost:8088/ (`docs/DEV_LOOP.md`).
- Docsite follow-ups: #674, then goapplib#386 and s3gen#13. mcpkit follow-up: panyam/mcpkit#1816.
- This run: PR 690 merged and closed #686. Dropped its thread. Its leftovers are #699, #689 and #698.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #565 and #579 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run. `OPENAI_API_KEY` works, and #690's gpt-5.5 runs used it.
- Run `dagbump dev off` in a repo before `dagbump apply` releases it. The release otherwise fails at the push, since the pre-push `dagbump dev check` refuses a repo with `go.work` from `dagbump dev on`. devloop#143 would release from a clean tree instead.
- Every session's qwen3-4b live runs share one llama-server on :8092. Don't stop a server another session's run is using. `make llm-serve MODEL=qwen3-4b` starts it with 32k-token slots, and leaves a running one alone.
- `gh pr merge --delete-branch` run from the main checkout also removes the PR's worktree, and any gitignored run output inside it. Point `TAU2_OUT` and other run folders outside the worktree, or copy them out before merging.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-28 (local:~/newstack/chakra/docs)
- **Ticket**: none in flight here.
- **Why**: the retriage moved work from benchmarks to five feature missions (#604, #605, #606, #623, #632).
- **Where it stopped**: PR 596 merged. The saved τ²-bench conversations of #568 and #595 sit, gitignored, in `benchmarks/tau2/bridge/tau2-runs/{gpt,qwen,595-gpt,595-qwen}` here, and `make tau2-rejudge TAU2_OUT=<one of them>` re-judges them.
- **Next action**: #611, #616, #624 or #635, one per worktree. For #604, #687 or #699.
- **Open questions**:
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `CLAUDE.md` is at 9,937 characters, against a cap of 10,000 and an aim of 6,000. Which sections should move to docs?
