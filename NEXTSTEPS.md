# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — no active mission. #473 (docsite) closed at 6/6, and v0.7.0 is released. Next: pick a mission with `retriage`.
- Mission #337 is paused. #471 holds parked work, and #481 is its next ready ticket.
- #438 (rented GPU through iplane): the live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: PR 482 and PR 483 merged, #473 closed, v0.7.0 released, and jaala moved to v0.7.0 (jaala PR 601).

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-04 (local:~/newstack/chakra/codex)
- **Ticket**: none. #473 closed, and no mission is active.
- **Why**: v0.7.0 shipped the docs site and the `vllm` type. The next mission decides what comes next.
- **Where it stopped**: v0.7.0 is tagged and released, and the quickstart passed against it. PR 483 moved the quickstart check to `release: published`, since a 15-tag push fires no push event. jaala requires v0.7.0 since jaala PR 601.
- **Next action**: run `retriage` to choose the next mission.
