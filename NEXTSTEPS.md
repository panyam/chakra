# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main: mission #541 is active, 9/14. PR 582 merged (#568, τ²-bench airline). Next ready: #569, #587, #590 or #591. The policy exercise last ran at 9c49c4d9 on the stub, with unchanged numbers. PR 586 (#581) is open in another session.
- Mission #337 is paused.
- This run: PR 582 merged as 9c49c4d9. Filed #591 under #541. Posted τ²-bench's row layout on #581. Dropped agentdyn-567 (#567 closed).

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #565 and #579 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run.
- Run `dagbump dev off` in a repo before `dagbump apply` releases it. The release otherwise fails at the push, since the pre-push `dagbump dev check` refuses a repo with `go.work` from `dagbump dev on`. devloop#143 would release from a clean tree instead.
- Every session's qwen3-4b live runs share one llama-server on :8092. Don't stop a server another session's run is using, and expect a long run to slow when a second one starts.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-18 (local:~/newstack/chakra/main)
- **Ticket**: none in flight here.
- **Why**: #541 wants a tool call that breaks a written policy refused across several steps, with the agent recovering.
- **Where it stopped**: PR 582 merged `make tau2`. The saved conversations sit, gitignored, in `eval/tau2/bridge/tau2-runs/{gpt,qwen}` in this checkout. The result rows point at them.
- **Next action**: pick #569, #587, #590 or #591. #591 needs no model. It replays each task's expected actions through the observer.
- **Open questions**:
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `CLAUDE.md` is at 9,999 characters, against a cap of 10,000 and an aim of 6,000. Which sections should move to docs?
