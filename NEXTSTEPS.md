# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #395 is active (23/26), with no ready ticket. #393, #394 and #438 are `waiting`. Next: close the mission, or file a new direction (see the main thread's open questions). The exercise last ran at 0609076.
- Missions #337 and #142 are paused, and #142's next ready ticket is #315.
- This run: PR 469 (#464, #467) merged. The worktrees feat-cascade-467, feat-offload-442, feat-calibrate-385, feat-checked-vote-453, feat-checks-411, feat-ladder-386, feat-math-cap-447, feat-mcts-392, feat-search-388 and feat-split-423 can go.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #393, #394 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-03 (local:~/newstack/chakra/main)
- **Ticket**: mission #395. No ready ticket.
- **Why**: a small local model answers more checkable questions when chakra runs its thinking as primitives.
- **Where it stopped**: wordprob's GSM8K ladder on 1.7B, at K=3: vote 0.81, checked vote 0.81, MCTS 0.73, beam search 0.65, best-first 0.62, chain of thought about 0.78 (README). No primitive has beaten the plain vote. Steering 1.7B with Haiku lost to Haiku alone on MATH (PR 463). Escalating 1.7B's answers to Haiku on its reply's mean logprob kept 43 of Haiku's 48 passes for 71% of Haiku's cost, and the answer's own logprobs barely separate right from wrong (PR 466, wordprob README). A Haiku judge gate passed 49.3/50 at twice Haiku's cost, and an 800-token length gate matched the logprob gate (PR 469). On MATH, 1.7B scores pass@1 0.56 and pass@16 0.90, with 34 problems solved only sometimes (NOTES.md, Eval).
- **Research**: the Haiku tables reran one case at a time (PR 469). With offloaded pages, `+ sub-agents` passes 20/20 on main and 14.7/20 on hard. The Flash-Lite tables still mix cases, and #454's rule leaves them.
- **Next action**: decide whether #395 closes. If it continues, file the next ticket.
- **Open questions**: should the mission move to the `math` set, where 1.7B solves 34 problems only sometimes? Would a cheaper judge keep the judge gate's 49.3/50 (PR 469 cost twice Haiku alone)? Options are 1.7B's own P(True), or Haiku checking without re-solving. Is a worked-example pool written in 1.7B's own style worth a ticket? #459's README names it as untried.
