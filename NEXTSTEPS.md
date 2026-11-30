# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #349 has all 32 tickets closed. Next: run `make exercise-agents`, post the closing log on #349 (the exercise was last logged at 9842a1e, and PRs 432, 434, 435, 436 and 437 merged since), then close the mission and make #395 active. That's a call for the user.
- Missions #337 and #142 are paused. #142's next ready ticket is #315. #395's 2026-11-30 comment lists what to move out of the agents and the A8 question to settle before #388.
- This run: PRs 436 and 437 merged and closed #413 (support on Flash-Lite and Haiku three times each, and the walk names the customers' share) and #416 (`SuiteReport.TagRows`, `make exercise ROWS=`, codeq's effort-by-tag step). Dropped threads feat/support-413 and feat/effort-416.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-11-30 (local:~/newstack/chakra/codex)
- **Ticket**: mission #349, all tickets closed.
- **Why**: each agent in `examples/agents/` should show what each step changes on its eval, on a live model.
- **Where it stopped**: PR 431 put the tools' argument descriptions in front of the model for the first time (NOTES.md, "A tool's argument descriptions"). So every README live table predates them. PR 431's comment has BIRD on Flash-Lite after the fix, 5, 15, 14, 17, 18, 19, with no earlier run of main's BIRD ladder to compare it with.
- **Next action**: run `make exercise-agents` and post #349's closing log, then ask the user to close #349 and make #395 active. support's and codeq's effort tables from PRs 436 and 437 already ran after PR 431, so they see the argument descriptions.
- **Open questions**: should every agent's README table be rerun now that the model sees its tools' argument descriptions? It's about a day of live runs. Leaning: rerun the agents whose tools take enumerated or formatted arguments first (research, analyst, support, copilot).
