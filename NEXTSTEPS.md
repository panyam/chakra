# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #142 (chakra 1.0 API) is active again (2/3). Next ready: #315, the root package restructure. `make api-report` is its exercise and runs in CI.
- Mission #337 is paused. #471 holds parked work, now #393, #394 and #438.
- This run: retriage closed #395 (done-when met, search lost to the vote) and parked its three waiting tickets in #471. PR 470 duplicated PR 469's #464 work and closed unmerged.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-04 (local:~/newstack/chakra/codex)
- **Ticket**: mission #142, next #315.
- **Why**: chakra 1.0 ships a reviewed, settled exported API.
- **Where it stopped**: #395 closed. Its results are in its closing log and wordprob's and research's READMEs, and its untried ideas are in its last comment.
- **Next action**: `/start-pr 315`. Read #315 and #40's no-consumer list first.
