# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- Five feature missions are active: #604 coding agent, #605 UI builder, #606 screen agent, #623 voice agent, #632 work agent. Each is worked in its own session and worktree. #604 has 2 of 13 tickets closed. Its exercise, `make coding-agent-exercise LIVE=deepseek`, last ran on 2026-12-27 as #690's control run. Mission #337 is paused, and #607's benchmarks are parked.
- `make dev` runs every demo with live reload at http://localhost:8088/ (`docs/DEV_LOOP.md`).
- Docsite follow-ups: #674, then goapplib#386 and s3gen#13. mcpkit follow-up: panyam/mcpkit#1816.
- coding-agent-steps-686 — #686, PR 690 — next: read the compaction experiment, then the batched-read prompt variant.
- This run: PR 688 merged, and #687 holds what's left of the spec work. Dropped PR 680's line, since it merged.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #565 and #579 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run.
- Run `dagbump dev off` in a repo before `dagbump apply` releases it. The release otherwise fails at the push, since the pre-push `dagbump dev check` refuses a repo with `go.work` from `dagbump dev on`. devloop#143 would release from a clean tree instead.
- Every session's qwen3-4b live runs share one llama-server on :8092. Don't stop a server another session's run is using. `make llm-serve MODEL=qwen3-4b` starts it with 32k-token slots, and leaves a running one alone.
- `gh pr merge --delete-branch` run from the main checkout also removes the PR's worktree, and any gitignored run output inside it. Point `TAU2_OUT` and other run folders outside the worktree, or copy them out before merging.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## coding-agent-steps-686

- **Last touched**: 2026-12-28 (local:~/newstack/chakra/coding-agent-steps-686)
- **Ticket**: #686, PR 690. #686's task files for two more repos moved to #689.
- **Why**: deepseek used all 40 steps on every task, and four of 11 never edited.
- **Where it stopped**: the shell fixes and the report's `steps`, `first_edit` and `rereads` are pushed. The control run gave checks 9/34, edited 8/11 and 27 risky asks, against 3/34, 7/11 and 42 in the baseline. The first edit still came at step 32 to 38. The compaction run uses `scratchpad/variants/compact100k.*.json`, which raises `maxTokens` from 60K to 100K.
- **Next action**: compare that run with the control, then try a system-prompt line asking for batched reads. Raise `maxSteps` last. Commit the chosen settings in `examples/dogfood/config.json` with the numbers.
- **Open questions**: 11 of the control's asks were `sed -n` reads, mostly of `~/go/pkg/mod`, plus 3 `which` and 1 `echo`. Should `examples/coding-agent/workspace.json` allow them? `sed` can write a file through its `w` command, but the sandbox confines writes to the workspace.

## main

- **Last touched**: 2026-12-28 (local:~/newstack/chakra/docs)
- **Ticket**: none in flight here.
- **Why**: the retriage moved work from benchmarks to five feature missions (#604, #605, #606, #623, #632).
- **Where it stopped**: PR 596 merged. The saved τ²-bench conversations of #568 and #595 sit, gitignored, in `benchmarks/tau2/bridge/tau2-runs/{gpt,qwen,595-gpt,595-qwen}` here, and `make tau2-rejudge TAU2_OUT=<one of them>` re-judges them.
- **Next action**: #611, #616, #624 or #635, one per worktree. #608 merged in PR 685.
- **Open questions**:
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `CLAUDE.md` is at 9,937 characters, against a cap of 10,000 and an aim of 6,000. Which sections should move to docs?
