# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #395 is active (19/26). Next ready: #464 (rerun research's tables one case at a time, with offloaded pages on), then #467. #466 (#18, #21) is open from another session. The scripted exercise last ran at d0f6d5e, after PR 463.
- Missions #337 and #142 are paused, and #142's next ready ticket is #315.
- This run: PR 465 (#442, research's offload ladder) merged. #393 and #394 moved to `waiting` until a search arm beats the plain vote. The worktree feat-offload-442 can go, along with the ones listed in earlier runs.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #393, #394 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-03 (local:~/newstack/chakra/codex)
- **Ticket**: mission #395. Next ready: #464, then #467.
- **Why**: a small local model answers more checkable questions when chakra runs its thinking as primitives.
- **Where it stopped**: wordprob's GSM8K ladder on 1.7B, at K=3: vote 0.81, checked vote 0.81, MCTS 0.73, beam search 0.65, best-first 0.62, chain of thought about 0.78 (README). No primitive has beaten the plain vote. Steering 1.7B with Haiku lost to Haiku alone on MATH (PR 463). On MATH, 1.7B scores pass@1 0.56 and pass@16 0.90, with 34 problems solved only sometimes (NOTES.md, Eval).
- **Research tables**: research, memory and support ran `PAR=4` against one shared state, so four research README tables mix cases (NOTES.md, Eval). They include the hard set's (#455). Run serially, offloaded pages halved hard-set cost and passed 2.3 more cases (research README, last section). #464 reruns the tables.
- **Next action**: take #464. Run with no `PAR`, since the agents now refuse it. The two-row hard ladder took 75 minutes.
- **Open questions**: should the mission move to the `math` set, where 1.7B solves 34 problems only sometimes? Is a worked-example pool written in 1.7B's own style worth a ticket? #459's README names it as untried. Does #464's library half change the repeat stub, or track "seen" per conversation?
