# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #541 is active, 0/4. Next ready: #560, the policy gate and `make policy-exercise`. The mission has no exercise until #560 merges.
- Mission #337 is paused.
- This run: PRs 548, 549, 550, 551, 554, 556 and 558 merged, and mission #524 closed. Dropped the #533 thread. PR 558 closed #552 and #553, and filed #559. PRs 551 and 554 closed #546 with oneauth v0.4.5's `outbound/entra`. Filed #565 (`waiting` on a real Databricks workspace), oneauth#615 and goapplib#379.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468 and #498 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505, in #471's Later list).
- `@panyam/chakra-web` (`surfaces/web/ts`) publishes to npm with each chakra release, through dagbump. The first publish needs an npm login that can publish under `@panyam`.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-18 (local:~/newstack/chakra/codex)
- **Ticket**: none in flight. #560 opens mission #541.
- **Why**: #541 wants a tool call that breaks a written policy refused across several steps, with the agent recovering.
- **Where it stopped**: PR 558 merged, so HostService has Cancel and a once-only Submit. #559 is open on #471. A Watch opened mid-turn waits for the turn, and the agentweb page has no stop button or resend yet.
- **Next action**: `/start-pr 560`. Read #541's Embedding section first, since it fixes the `PolicyDecider` shape.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off.
