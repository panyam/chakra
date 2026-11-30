# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #349 (29/32) — #430 is in flight as PR 435 (feat/format-430), so the next free ticket is #413, then #416. Exercise ran at 5bd40f7 after PRs 432 and 434, and every ladder climbs.
- Missions #337 and #142 are paused. #142's next ready ticket is #315.
- This run: PR 434 merged and closed #335 (exec frame `ts`, summary `durationMs`, a real `--version`, `make install-agentchat`) and #419. Filed #433 (`waiting`). PR 431's research table on Flash-Lite is still to post.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #433 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-11-30 (local:~/newstack/chakra/codex)
- **Ticket**: mission #349. #430 has PR 435 open. Free: #413, #416.
- **Why**: each agent in `examples/agents/` should show what each step changes on its eval, on a live model.
- **Where it stopped**: PR 431 put the tools' argument descriptions in front of the model for the first time (NOTES.md, "A tool's argument descriptions"). So every README live table predates them. PR 431's comment has BIRD on Flash-Lite after the fix, 5, 15, 14, 17, 18, 19, with no earlier run of main's BIRD ladder to compare it with.
- **Next action**: post research's Flash-Lite table on PR 431. Run `make exercise LIVE=gemini-flash-lite` in `examples/agents/research` if this session's run never reached the PR.
- **Open questions**: should every agent's README table be rerun now that the model sees its tools' argument descriptions? It's about a day of live runs. Leaning: rerun the agents whose tools take enumerated or formatted arguments first (research, analyst, support, copilot).
