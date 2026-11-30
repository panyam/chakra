# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #349 (22/28) — next: #405, research's next steps. Exercise last ran at a3bbae2 after PR 418, and every ladder climbs.
- Missions #337 and #142 are paused. #142's next ready ticket is #315.
- This run: PR 418 merged and closed #403. Filed #416 (effort as a router arm) and #419 (a `surfaces/web` flake, `waiting`). Dropped the #337 thread, since #338 and #334 are closed.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #419 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29, so the 500-a-day quota no longer stops a `REPEATS=3` run.

## main

- **Last touched**: 2026-11-29 (local:~/newstack/chakra/codex)
- **Ticket**: mission #349, next ready #405, then #408, #410, #411, #413 and #416.
- **Why**: each agent in `examples/agents/` should show what each step changes on its eval, on a live model.
- **Where it stopped**: PR 418 merged. codeq's effort ladder has three-run tables on gemini-flash-lite and haiku in `examples/agents/codeq/README.md`. Haiku at max effort runs out of the eight-step cap. #416 could raise `MaxSteps` for that ladder.
- **Next action**: start #405. Its Flash-Lite rows waited on the free tier's quota, and the paid key removes that wait.
