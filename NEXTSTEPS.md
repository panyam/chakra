# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #395 is active (18/24). `queue.sh` names #389 next, which another session is building, then #18. The scripted exercise last ran at b725106, after PR 462. The live Flash-Lite split run is from PR 462.
- Missions #337 and #142 are paused, and #142's next ready ticket is #315.
- This run: PR 462 (#423, codeq's split steps) merged. The worktrees feat-ladder-386, feat-search-388, feat-mcts-392, feat-checked-vote-453, feat-worked-examples-391, feat-math-cap-447 and feat-split-423 can go.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-02 (local:~/newstack/chakra/codex)
- **Ticket**: mission #395. Next ready: #389 (in progress elsewhere), then #18.
- **Why**: a small local model answers more checkable questions when chakra runs its thinking as primitives.
- **Where it stopped**: wordprob's GSM8K ladder on 1.7B, at K=3: vote 0.81, checked vote 0.81, MCTS 0.73, beam search 0.65, best-first 0.62, chain of thought about 0.78 (README). Every arithmetic check has failed to beat the vote, because 1.7B's wrong drafts mostly hold their arithmetic. Worked examples (`LADDER=examples`) scored 0.72, because 1.7B copies their terse style (NOTES.md, Eval). Live runs of that ladder need the Qwen3-Embedding server on 8096 (README). On MATH, 1.7B scores pass@1 0.56 and pass@16 0.90, with 34 problems solved only sometimes. A 4096 cap didn't change pass@1 (NOTES.md, Eval). The profile's qwen3 connections cap at 4096.
- **Hard sets (#455)**: Haiku's bare step passes about half of each hard ladder. The steps that helped hand it a signal, sub-agents on research and the test runner on codefix (NOTES.md, Eval).
- **Split steps (#423)**: on Flash-Lite at minimal, code walking the hops took codeq from 11.0 to 14.7 of 20 with no reasoning tokens. The "only through" questions fail in the plan, which leaves out the minus (codeq README, "Splitting the question").
- **Next action**: #389 is in another session. Settle the MATH question below, or take #18.
- **Open questions**: should #389 (a strong model running the search as tools) still go ahead, now that search loses on 1.7B? Should the mission move to the `math` set? #447 confirmed its baseline, and 1.7B solves 34 problems there only some of the time. On GSM8K, no primitive has beaten the plain vote yet. Is a worked-example pool written in 1.7B's own style worth a ticket? #459's README names it as untried.
