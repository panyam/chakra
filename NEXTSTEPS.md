# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #473 (`mission_docsite`) is active. Next ready ticket: #474, which adds `make docsite-exercise`, the generator and the Pages workflow.
- #142 closed. v0.6.0 released with the package split.
- Mission #337 is paused. #471 holds parked work (#393, #394, #438).
- #438 (rented GPU through iplane): PR 480 added the `vllm` connection type, and iplane PR 477 pins its router's passthrough. A retriage closed #438 into #471's Later list. The live calibration still needs a RunPod key and a spending cap. Recipe: wordprob README, "Running on a rented GPU".
- This run: PR 480 (#438's `vllm` type) merged. Earlier: #142 closed, v0.6.0 released, and a retriage closed #16, #17 and #36.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329, #433 and #468 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-04 (local:~/newstack/chakra/codex)
- **Ticket**: mission #473. Next ready ticket is #474.
- **Why**: chakra's exported API is settled. The docs come next so a newcomer can find it and use it, before the 1.0 tag.
- **Where it stopped**: #142 closed and v0.6.0 is tagged in every module. Retriage created #473 with tickets #474 to #477 and moved #42 onto it. It closed #16 and #17 because their children shipped, and #36 because #473 supersedes it.
- **Next action**: start #474. Copy mcpkit's `docs/site`, add `make docsite-exercise`, and keep `/benchmarks/` publishing.
- **Open questions**: jaala uses the old root names and breaks when it moves to v0.6.0. A mechanical rename and `goimports` fix it. Should that land in jaala now?
