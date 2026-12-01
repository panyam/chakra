# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #395 is active (5/19). The next ready ticket is #388, the search primitive, judged against wordprob's vote row (42/50 on qwen3-1.7b). The exercise ran at 1beb9c4 and works.
- Mission #349 is closed. Missions #337 and #142 are paused, and #142's next ready ticket is #315.
- This run: #386 and #387 (PR 445) and the MATH ladder (PR 443) merged. Dropped feat/wordprob-ladder-386-387's worktree.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-01 (local:~/newstack/chakra/codex)
- **Ticket**: mission #395. Next ready: #388.
- **Why**: a small local model answers more checkable questions when chakra runs its thinking as primitives.
- **Where it stopped**: wordprob's ladder on 1.7B is bare 8.3, chain of thought 39, vote 42, calc under the vote 37 (README, #395's log). Calc doesn't help 1.7B, because its misses are setup errors. The `math` ladder has the same four steps and has only been calibrated, not laddered.
- **Next action**: check `gh pr list --search 388`, then `/start-pr 388`. Decide whether #20 (library vote, per-repeat seeds) goes first.
- **Open questions**: should #388 be measured on GSM8K, where the vote leaves 8 misses, or on the `math` set, where 1.7B gets 32 problems only sometimes? The math set has more room. Should #349's other README live tables be rerun after PR 431? Research's are rerun under #439.
