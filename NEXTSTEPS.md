# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- Next: #599 in a fresh session, before #590 and #569. It moves each benchmark's chakra configuration and bridge into `benchmarks/<name>/`, so feature work and benchmark work sit apart. Wait until PR 596 merges.
- main: mission #541 is active, 12/15. PR 594 merged as bf11ae44 (#591, the τ²-bench judge check). Next ready: #569, #590 or #595. The stub policy exercise passed at bf11ae44, and the mission log is on #541.
- Mission #337 is paused.
- This run: PR 594 merged. Filed #595 under #541. A patch release follows, then `/start-pr 595`.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #565 and #579 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run.
- Run `dagbump dev off` in a repo before `dagbump apply` releases it. The release otherwise fails at the push, since the pre-push `dagbump dev check` refuses a repo with `go.work` from `dagbump dev on`. devloop#143 would release from a clean tree instead.
- Every session's qwen3-4b live runs share one llama-server on :8092. Don't stop a server another session's run is using, and expect a long run to slow when a second one starts. Nothing in the repo starts it (#595). PR 594's runs used `llama-server -m ~/models/qwen3/Qwen3-4B-Q4_K_M.gguf --port 8092 -np 3 -c 49152 --alias qwen3-4b --jinja`.
- `gh pr merge --delete-branch` run from the main checkout also removes the PR's worktree, and any gitignored run output inside it. Point `TAU2_OUT` and other run folders outside the worktree, or copy them out before merging.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-18 (local:~/newstack/chakra/main)
- **Ticket**: none in flight here.
- **Why**: #541 wants a tool call that breaks a written policy refused across several steps, with the agent recovering.
- **Where it stopped**: PR 594 merged the judge check. #568's saved conversations sit, gitignored, in `eval/tau2/bridge/tau2-runs/{gpt,qwen}` here. #591's reruns lost their transcripts with the PR worktree, so only their result rows remain.
- **Next action**: `/start-pr 595`. Its cancellation-reason and missing-step checks can start on the saved runs and `make tau2-vai`, with no model.
- **Open questions**:
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `CLAUDE.md` is at 9,982 characters, against a cap of 10,000 and an aim of 6,000. Which sections should move to docs?
