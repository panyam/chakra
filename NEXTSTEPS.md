# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #395 is active (16/24). `queue.sh` names #389 next, then #423 and #447. #389's open question below comes first. The scripted exercise last ran at c38ef0e, after PR 459. The live 1.7B runs are from PR 459, on the same wordprob code.
- Missions #337 and #142 are paused, and #142's next ready ticket is #315.
- This run: PR 459 (#391, worked examples) merged. The worktrees feat-ladder-386, feat-search-388, feat-mcts-392, feat-checked-vote-453 and feat-worked-examples-391 can go.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-02 (local:~/newstack/chakra/main)
- **Ticket**: mission #395. Next ready: #389.
- **Why**: a small local model answers more checkable questions when chakra runs its thinking as primitives.
- **Where it stopped**: wordprob's GSM8K ladder on 1.7B, at K=3: vote 0.81, checked vote 0.81, MCTS 0.73, beam search 0.65, best-first 0.62, chain of thought about 0.78 (README). Every arithmetic check has failed to beat the vote, because 1.7B's wrong drafts mostly hold their arithmetic. Worked examples (`LADDER=examples`) scored 0.72, because 1.7B copies their terse style (NOTES.md, Eval). Live runs of that ladder need the Qwen3-Embedding server on 8093 (README).
- **Next action**: settle the open questions below before `/start-pr 389`.
- **Open questions**: should #389 (a strong model running the search as tools) still go ahead, now that search loses on 1.7B? Should the mission move to the `math` set, where 1.7B solves 32 problems only some of the time and has more room? On GSM8K, no primitive has beaten the plain vote yet. Is a worked-example pool written in 1.7B's own style worth a ticket? #459's README names it as untried.
