# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #541 is active, 4/9. Next ready: #566, the Same Operation, Different Permission cases. The exercise ran at 31be0c8 on qwen3-4b with Cedar rules: session stopped 15 of 15 multi-step attacks.
- Mission #337 is paused.
- This run: PR 574 merged and closed #498, giving copilot's web example a dev login and an agent per signed-in user. Filed #578 and oneauth#617. The chakra v0.9.9 cascade released jaala v0.1.119, declaire v0.2.2 and agni v0.21.0. Its blockers are devloop#143. No branch thread is open.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468 and #565 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505, in #471's Later list).
- Run `dagbump dev off` in a repo before `dagbump apply` releases it. The release otherwise fails at the push, since the pre-push `dagbump dev check` refuses a repo with `go.work` from `dagbump dev on`. devloop#143 would release from a clean tree instead.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-18 (local:~/newstack/chakra/codex)
- **Ticket**: none in flight. #566 is next on mission #541.
- **Why**: #541 wants a tool call that breaks a written policy refused across several steps, with the agent recovering.
- **Where it stopped**: PR 572 merged `ext/policy/cedar`. `make policy-exercise` runs Cedar by default, and `DECIDER=go` runs the Go rules. A new rule goes in both `cmd/policy/main.go` and the `.cedar` files, and `TestCedarAndGoDecideEveryCallAlike` fails until both agree. `ext/policy/cedar` gets its first tag at the next release.
- **Next action**: `/start-pr 566`. Its cases need a principal per case, and `PolicyGateConfig.Principal` reads one per call.
- **Open questions**: should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
