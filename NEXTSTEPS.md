# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #473 (`mission_docsite`) is at 6/6 tickets closed. The exercise passed at 517ec67 (29 pages, 0 broken links, 40 snippets, 0 failed). Next: the user checks the site by eye, then closes #473 and picks the next mission.
- Mission #337 is paused. #471 holds parked work, and #481 is its next ready ticket.
- #438 (rented GPU through iplane): the live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: PR 482 (#479, #42) merged and PR 478 (#474 to #477) merged before it. Dropped the docsite/473 and docsite/479-42 threads.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.
- The next release must bump `docs/QUICKSTART.md`'s pin first. `make tag` refuses otherwise.

## main

- **Last touched**: 2026-12-04 (local:~/newstack/chakra/codex)
- **Ticket**: mission #473, all six tickets closed.
- **Why**: a newcomer reads https://panyam.github.io/chakra/ and builds a working agent from it.
- **Where it stopped**: PR 482 merged and the mission log is posted on #473. The site has 7 `go sketch` blocks left, and they are deliberate fragments.
- **Next action**: read the live site as a newcomer. If it holds up, close #473 and move its Later lines per CONVENTIONS, then pick the next mission with `retriage`.
- **Open questions**: jaala uses the old root names and breaks when it moves to v0.6.0. A mechanical rename and `goimports` fix it. Should that land in jaala now?
