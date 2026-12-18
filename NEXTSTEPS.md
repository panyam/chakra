# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #541 is active, 4/9. #566 merged in PR 573. Next: #31 is in PR 575, in another session on `dojo-31`. After it, #563 and #568. The exercise last ran at 5d902e02 on the stub.
- Mission #337 is paused. mcpkit's #1580 closed 8/8 on 2026-12-18, after `make host-exercise` passed.
- This run: PR 577 merged `ext/a2a` and closed #78 and #576 (P3s on #471). mcpkit#1576 closed as not planned, and mcpkit#1577 moved here as #576. Filed #579 for the deferred A2A items. Dropped the stale `/start-pr 566` action.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468 and #565 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505, in #471's Later list).
- Run `dagbump dev off` in a repo before `dagbump apply` releases it. The release otherwise fails at the push, since the pre-push `dagbump dev check` refuses a repo with `go.work` from `dagbump dev on`. devloop#143 would release from a clean tree instead.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-18 (local:~/newstack/chakra/codex)
- **Ticket**: none in flight here. #31 is in PR 575, in another session.
- **Why**: #541 wants a tool call that breaks a written policy refused across several steps, with the agent recovering.
- **Where it stopped**: PR 577 merged `ext/a2a`. `docs/DESIGN.md` Scope now says agent protocols live in chakra, each on its official SDK in a satellite module. `ext/a2a` gets its first tag at the next release.
- **Next action**: once PR 575 merges, `/start-pr 563` (an OTel `DecisionRecorder`), or #568 if #31's numbers point there.
- **Open questions**:
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `CLAUDE.md` is at 9,999 characters, against a cap of 10,000 and an aim of 6,000. Which sections should move to docs?
