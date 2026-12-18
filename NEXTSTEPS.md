# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main: mission #541 is active, 8/13. PR 583 merged (part of #567). Other sessions hold #568 (PR 582) and #581 (PR 586). Next ready: #569, #587 or #590. The policy exercise last ran at d5a2c4d4 on the stub.
- agentdyn-567: #567, next: when the qwen3-4b run in `../agentdyn-567` ends, open the results PR that closes #567.
- Mission #337 is paused. mcpkit's #1580 closed 8/8 on 2026-12-18, after `make host-exercise` passed.
- This run: PR 583 merged as 1afd179. Filed #590 under #541 and posted the result-row shape on #581.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #565 and #579 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run.
- Run `dagbump dev off` in a repo before `dagbump apply` releases it. The release otherwise fails at the push, since the pre-push `dagbump dev check` refuses a repo with `go.work` from `dagbump dev on`. devloop#143 would release from a clean tree instead.
- Every session's qwen3-4b live runs share one llama-server on :8092. Don't stop a server another session's run is using, and expect a long run to slow when a second one starts.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## agentdyn-567

- **Last touched**: 2026-12-18 (local:~/newstack/chakra/agentdyn-567)
- **Ticket**: #567. PR 583 merged the code and docs, with "Part of #567".
- **Why**: #567 wants one qwen3-4b table with all three arms on AgentDyn, beside the same arms on AgentDojo banking.
- **Where it stopped**: `make agentdyn LIVE=qwen3-4b` and then `make agentdojo LIVE=qwen3-4b AGENTDOJO_OUT=eval/agentdojo/bridge/agentdojo-runs-567` are running in the worktree, as task b2yi2ei89. Logs go to `eval/agentdojo/bridge/agentdyn-runs` and `agentdojo-runs-567`. Rows go to `benchmarks/results/{agentdyn,agentdojo}/`. A rerun of either target resumes from its logs.
- **Next action**: branch from main, copy the rows in, add the table from `uv run run.py --table` to the bridge README's AgentDyn section, and open a PR that closes #567. Then stop llama-server on :8092 if no other session still uses it.
- **Open questions**: none.

## main

- **Last touched**: 2026-12-18 (local:~/newstack/chakra/codex)
- **Ticket**: none in flight here.
- **Why**: #541 wants a tool call that breaks a written policy refused across several steps, with the agent recovering.
- **Where it stopped**: PR 584 merged. The session arm passes a password the user's request gives, and still refuses `update_user_info` after outside content. The bridge README has gpt-5.4-mini's 3-run table. qwen3-4b didn't rerun, because its server on :8092 was down.
- **Next action**: once PRs 582 and 586 merge, run `make agentdojo LIVE=qwen3-4b` for session, then pick #569, #587 or #590.
- **Open questions**:
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `CLAUDE.md` is at 9,999 characters, against a cap of 10,000 and an aim of 6,000. Which sections should move to docs?
