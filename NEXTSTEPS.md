# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- feat/effort-416 — #416 — next: put run A's rows in `codeq/testdata/effort-rows.json`, run the effort ladder again, and open the PR.
- feat/support-413 — #413 — next: put support's Flash-Lite and Haiku REPEATS=3 tables in the README, re-record the walk, and open the PR.
- main — mission #349 (30/32) — #413 and #416 are the last two, both in flight in local worktrees. The exercise was last logged at 9842a1e, and 3 PRs have merged since (432, 434, 435) with no log on #349.
- Missions #337 and #142 are paused. #142's next ready ticket is #315. #395 is next once #349 closes, and its 2026-11-30 comment lists what to move out of the agents and the A8 question to settle first.
- This run: PR 435 merged and closed #430 (ext/lsp reports new problems in files a write didn't touch, `exec.Config.Formatters`).

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-11-30 (local:~/newstack/chakra/codex)
- **Ticket**: mission #349. #413 and #416 are in flight on their own branches.
- **Why**: each agent in `examples/agents/` should show what each step changes on its eval, on a live model.
- **Where it stopped**: PR 431 put the tools' argument descriptions in front of the model for the first time (NOTES.md, "A tool's argument descriptions"). So every README live table predates them. PR 431's comment has BIRD on Flash-Lite after the fix, 5, 15, 14, 17, 18, 19, with no earlier run of main's BIRD ladder to compare it with.
- **Next action**: post research's Flash-Lite table on PR 431. Run `make exercise LIVE=gemini-flash-lite` in `examples/agents/research` if this session's run never reached the PR.
- **Open questions**: should every agent's README table be rerun now that the model sees its tools' argument descriptions? It's about a day of live runs. Leaning: rerun the agents whose tools take enumerated or formatted arguments first (research, analyst, support, copilot).

## feat/effort-416

- **Last touched**: 2026-11-30 (local:~/newstack/chakra/feat-effort-416, not pushed)
- **Ticket**: #416
- **Why**: codeq's effort ladder gets an "effort by tag" step, where `TableRouter` picks each question's effort from rows recorded in an earlier run.
- **Where it stopped**: commit ef3e417 adds `SuiteCase.Tags`, `SuiteReport.TagRows`, `make exercise ROWS=<file>` and the step. `testdata/effort-rows.json` is still `[]`. Run A (`LADDER=effort LIVE=gemini-flash-lite REPEATS=3 ROWS=...`) writes the rows to the session scratchpad, which a reboot clears. Rerun it if the file is gone.
- **Next action**: copy run A's rows into `codeq/testdata/effort-rows.json`, run `make exercise LADDER=effort LIVE=gemini-flash-lite` again, and compare "effort by tag" with "effort high" in codeq's README.
- **Open questions**: `byTagLambda` is 5, so a cent per question weighs 0.05 against pass rate. negation has one question, so 3 cases with REPEATS=3, under `MinCases` 5, and it routes on the whole-set row.

## feat/support-413

- **Last touched**: 2026-11-30 (local:~/newstack/chakra/feat-support-413, not pushed)
- **Ticket**: #413
- **Why**: support's ladder on a weaker model, with repeats, so the policy guard and the citations step show what they add.
- **Where it stopped**: commit ba85bd5 makes the walk's cost line name the simulated customers' share. `make exercise REPEATS=3` ran on Flash-Lite and on Haiku, with logs in the session scratchpad.
- **Next action**: put both tables in `examples/agents/support/README.md`, then `make record LIVE=haiku` and `make walk-md LIVE=haiku` so WALK.md shows the customers' share, then open the PR.
