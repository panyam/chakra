# ❌ make ci failed at 8464254ba834

| | |
|-|-|
| Commit | [8464254ba834](https://github.com/panyam/chakra/commit/8464254ba834ee6cee92d8d5e3fccecf1c6a3dea) |
| Branch | `main` |
| Machine | Srirams-MacBook-Pro |
| Finished | 2026-12-17 23:42 UTC |
| Took | 846s |
| Summary | all: 14 steps, 1178 Go tests passed in 30 packages, FAILED: module-tests |

## Steps

| Step | Result | Details |
|-|-|-|
| no-binaries | pass | 9s |
| ext-isolation | pass | 0s |
| dep-consistency | pass | 0s |
| check-fmt | pass | 0s |
| tagged-requires | pass | 2s |
| vet | pass | 115s |
| api-report | pass | 2s |
| module-tests | FAIL | 154s. Log: /Users/sri/.cache/local-ci/serve/artifacts/panyam_chakra/695-8464254ba834/module-tests.log |
| docsite-exercise | pass | 187s |
| check-workflows | pass | 1s |
| web-unit-tests | pass | 2s |
| web-e2e | pass | 21s |
| fetch-bird | pass | 2s |
| example-tests | pass | 351s |

## Last 50 lines of the log

~~~~text
ci: all (logs in /Users/sri/.cache/local-ci/serve/artifacts/panyam_chakra/695-8464254ba834)
ci: no-binaries start
ci: no-binaries pass, 9s
ci: ext-isolation start
ci: ext-isolation pass, 0s
ci: dep-consistency start
ci: dep-consistency pass, 0s
ci: check-fmt start
ci: check-fmt pass, 0s
ci: tagged-requires start
ci: tagged-requires pass, 2s
ci: vet start
ci: vet pass, 115s
ci: api-report start
ci: api-report pass, 2s
ci: module-tests start
ci: module-tests FAIL, 154s. Log: /Users/sri/.cache/local-ci/serve/artifacts/panyam_chakra/695-8464254ba834/module-tests.log
  --- FAIL: TestGraceHoldsDuringInputPause (0.65s)
  FAIL
  FAIL	github.com/panyam/chakra	106.550s
  --- FAIL: TestSendStopsWaitingWhenTheTurnIsCancelled (0.07s)
  FAIL
  FAIL	github.com/panyam/chakra/provider	19.989s
  FAIL
ci: docsite-exercise start
ci: docsite-exercise pass, 187s
ci: check-workflows start
ci: check-workflows pass, 1s
ci: web-unit-tests start
ci: web-unit-tests pass, 2s
ci: web-e2e start
ci: web-e2e pass, 21s
ci: fetch-bird start
ci: fetch-bird pass, 2s
ci: example-tests start
ci: example-tests pass, 351s
local-ci-summary: all: 14 steps, 1178 Go tests passed in 30 packages, FAILED: module-tests
make: *** [ci] Error 1
~~~~
