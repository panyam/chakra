# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #395 is active (1/16). Its next ready ticket is #385: measure pass@1 against pass@k on small local models, and make the exercise runnable. #423 and #424 are ready too.
- Mission #349 closed on 2026-11-30 with its closing log. Missions #337 and #142 are paused. #142's next ready ticket is #315.
- This run: closed #349 and made #395 active. CLAUDE.md names #395.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-11-30 (local:~/newstack/chakra/main)
- **Ticket**: mission #395. Next ready: #385.
- **Why**: a weak local model answers more checkable questions when chakra runs its thinking as primitives.
- **Where it stopped**: #395's comments list the patterns to move out of #349's agents, and the A8 question to settle before #388's search.
- **Next action**: `/start-pr 385`. Pick the local models and the task from codeq, analyst (Spoke or BIRD) and codefix.
- **Open questions**: should #349's README live tables be rerun now that the model sees its tools' argument descriptions (PR 431)? support's and codeq's effort tables already are. The rest is about a day of live runs.
