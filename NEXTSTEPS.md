# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #395 is active (3/18). The next ready ticket is #388, the search primitive. #386 and #387 (both P1) and #423 are ready too. The exercise ran at b1d757f and works: wordprob `bare` passes 40/50 on qwen3-1.7b.
- Mission #349 is closed. Missions #337 and #142 are paused, and #142's next ready ticket is #315.
- This run: #385 (PR 441) and #424 (PR 440) merged. Filed #439 to move research's main ladder to minimal-effort sub-agents, and #442 (waiting on #439) to offload fetched pages.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-11-30 (local:~/newstack/chakra/codex)
- **Ticket**: mission #395. Next ready: #388.
- **Why**: a small local model answers more checkable questions when chakra runs its thinking as primitives.
- **Where it stopped**: #385 picked wordprob on qwen3-1.7b as the subject (pass@1 0.80, pass@16 0.92). Its ladder has one step, `bare`. #395's comments list the patterns to move out of #349's agents, and the A8 question to settle before #388.
- **Next action**: check `gh pr list --search <n>` for #388, #386 and #387, then `/start-pr` the first one that's free. #386 adds wordprob's next steps.
- **Open questions**: should #349's other README live tables be rerun now that the model sees its tools' argument descriptions (PR 431)? Research's are rerun under #439, and support's and codeq's already were.
