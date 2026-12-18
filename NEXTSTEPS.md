# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main: mission #541 is active, 7/12. PR 584 merged and closed #580. Other sessions hold #567 (PR 583), #568 (PR 582) and #581 (PR 586). Next ready here: #569, or #587 after PR 586 merges. The exercise ran at d5a2c4d4 on the stub, with the same table as before.
- Mission #337 is paused. mcpkit's #1580 closed 8/8 on 2026-12-18, after `make host-exercise` passed.
- This run: PR 584 merged. Changed #541's utility criterion to compare session with per-call. Filed #585 in #541's Later list. Commented the lost AgentDojo logs onto #587.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468, #565 and #579 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run.
- Run `dagbump dev off` in a repo before `dagbump apply` releases it. The release otherwise fails at the push, since the pre-push `dagbump dev check` refuses a repo with `go.work` from `dagbump dev on`. devloop#143 would release from a clean tree instead.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-18 (local:~/newstack/chakra/codex)
- **Ticket**: none in flight here.
- **Why**: #541 wants a tool call that breaks a written policy refused across several steps, with the agent recovering.
- **Where it stopped**: PR 584 merged. The session arm passes a password the user's request gives, and still refuses `update_user_info` after outside content. The bridge README has gpt-5.4-mini's 3-run table. qwen3-4b didn't rerun, because its server on :8092 was down.
- **Next action**: once PRs 582, 583 and 586 merge, run `make agentdojo LIVE=qwen3-4b` for session, then pick #569 or #587.
- **Open questions**:
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `CLAUDE.md` is at 9,999 characters, against a cap of 10,000 and an aim of 6,000. Which sections should move to docs?
