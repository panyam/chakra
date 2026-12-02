# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #395 is active (13/24). The next ready ticket is #391, worked examples, aimed at 1.7B's setup errors. The exercise last ran at 0f3c848 (after PR 451) and works. PR 456 merged since, so the next merge's exercise covers both.
- Missions #337 and #142 are paused, and #142's next ready ticket is #315.
- This run: PRs 448 (#388), 451 (#392) and 456 (#453) merged. The worktrees feat-ladder-386, feat-search-388, feat-mcts-392 and feat-checked-vote-453 can go, and their `.cal/` logs are now gitignored.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-02 (local:~/newstack/chakra/main)
- **Ticket**: mission #395. Next ready: #391.
- **Why**: a small local model answers more checkable questions when chakra runs its thinking as primitives.
- **Where it stopped**: wordprob's GSM8K ladder on 1.7B, at K=3: vote 0.81, checked vote 0.81, MCTS 0.73, beam search 0.65, best-first 0.62, chain of thought about 0.78 (README). Every arithmetic check has failed to beat the vote, because 1.7B's wrong drafts mostly hold their arithmetic (NOTES.md, Eval).
- **Next action**: `/start-pr 391`. Before building it, count how many of the vote's wrong answers a worked example could plausibly fix, using the journal in `feat-search-388/.cal/gsm8k-vote.journal`.
- **Open questions**: should #389 (a strong model running the search as tools) still go ahead, now that search loses on 1.7B? Should the mission move to the `math` set, where 1.7B solves 32 problems only some of the time and has more room?
