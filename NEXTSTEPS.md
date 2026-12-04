# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #142 (chakra 1.0 API) has all 3 tickets closed, and `make api-report` passes at 8aa6ba5. Next: you decide whether #142 closes, then pick the next active mission.
- Mission #337 is paused. #471 holds parked work (#393, #394, #438).
- This run: PR 472 merged (#315). The root package's implementations moved to provider, store, memory, think and chakratest.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-04 (local:~/newstack/chakra/codex)
- **Ticket**: mission #142. No ready ticket.
- **Why**: chakra 1.0 ships a reviewed, settled exported API.
- **Where it stopped**: PR 472 merged. The root exports 851 names, down from 1,141, and the mission log on #142 has the counts per package.
- **Next action**: decide whether #142 closes. Its done-when items look met: the restructure is done, #40 is closed, and `make api-report` runs in CI.
- **Open questions**: jaala uses the old root names and breaks at the next chakra tag. The same mechanical rename and `goimports` fix it, as tried on a scratch copy. Should that land in jaala right after the tag?
