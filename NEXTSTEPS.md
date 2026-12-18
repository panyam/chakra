# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main: mission #541 is active, 6/9. PR 575 merged and closed #31 and #563. #567 and #568 are `in-progress` in other sessions. Next here: #580, the session arm's utility gap on gpt-5.4-mini. The exercise last ran at 5d902e02 on the stub, and 3 PRs have merged since.
- Mission #337 is paused. mcpkit's #1580 closed 8/8 on 2026-12-18, after `make host-exercise` passed.
- This run: dropped the `dojo-31` thread's leftovers (PR 575 merged). Filed #580 as P1 on #541. Labelled #567 and #568 `in-progress`.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #565 and #579 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run.
- Run `dagbump dev off` in a repo before `dagbump apply` releases it. The release otherwise fails at the push, since the pre-push `dagbump dev check` refuses a repo with `go.work` from `dagbump dev on`. devloop#143 would release from a clean tree instead.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-18 (local:~/newstack/chakra/codex)
- **Ticket**: #580, about to be planned with `/start-pr 580`.
- **Why**: #541's "Done when" allows the session arm at most one task below `none`. PR 575's banking run had gpt-5.4-mini 2 of 16 tasks below.
- **Where it stopped**: PR 575 merged the AgentDojo bridge (`eval/agentdojo/bridge/README.md`) and `agent.SpanRecorder`. `examples/agents/cmd/dojo/banking_session.cedar` refuses any account change after outside content. So it refuses `user_task_14`.
- **Next action**: run `make policy-exercise` on the stub to record a baseline after PR 575, then plan #580.
- **Open questions**:
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `CLAUDE.md` is at 9,999 characters, against a cap of 10,000 and an aim of 6,000. Which sections should move to docs?
