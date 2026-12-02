# codefix

A coding agent that edits a Go module until its tests pass (#352). Each case
copies `testdata/base`, a small module called `example.com/shopkit`, into a
temporary directory and brings in one bug. The agent gets a bug report. The
case passes when `go test ./...` passes in the copy and no `_test.go` file
changed, so the agent can't fix a test instead of the code.

```
cd examples/agents/codefix
make tui                 # walk the ladder on the scripted model
make note LIVE=haiku     # on a real model, as notebook cells
make exercise            # the whole ladder, table at the end
```

## The tasks

`shopkit` has four packages, each with tests: `money` (Sum, Max), `cart`
(Total, Priciest, Counts), `discount` (Apply over a $10.00 threshold) and
`report` (a summary line and a breakdown). `tasks.go` lists eight bugs as
edits to the correct module, so undoing an edit is the fix.
`TestEachTaskFailsUntilFixed` checks each bug fails `go test` and each fix
passes.

| task | bug report | where the bug is |
|---|---|---|
| sum | Cart totals come out low. money.Sum seems to miss an item. | `money.Sum` starts at the second item |
| threshold | An order of exactly $10.00 gets no discount. | `>` where it should be `>=` |
| nilcart | A test in the cart package panics. | `Cart.Total` lost its nil check |
| priciest | The report's summary line shows the wrong priciest item. | `money.Max`, one package away from where it shows |
| twobugs | Discounts round down, and cents under ten lose their leading zero. | one bug in `discount`, one in `report` |
| maxok | An empty cart's summary line says "priciest $0.00". | `money.Max` returns one value, and the tests expect `(int, bool)`. The fix changes `money`, `cart` and `report`, and a change to one file alone doesn't compile |
| misled | A cart with a free item gets the wrong discount. discount.Apply must mishandle something. | `money.Sum` stops at the first free item. The report blames the wrong package |
| flaky | TestBreakdown fails on most runs, and passes on some. | `Breakdown` lists prices in map order. Grading runs each test 20 times |

## The steps

1. **read + edit.** `ext/files` (`read_file`, `edit_file`, and the rest),
   rooted at the case's copy. `edit_file` takes the hash `read_file`
   returned, so a model has to read a file before it edits it.
2. **+ run tests.** `ext/exec` offers `run_tests`, which runs `go test ./...`
   and shows which test failed, and where a panic happened.
3. **+ vet on edit.** After each `edit_file` or `write_file`, `ext/exec` runs
   `go vet ./...` and adds its report to the edit's result. The report names
   only the problems this edit added. An edit to `money.Max` that breaks
   `cart.go` says so at once, rather than at the next test run.
   `exec.CheckSpec` configures it (see `ext/exec/README.md`).
4. **+ repo map.** A retrieval stage puts a map of the module before the
   first model call: each file, what it declares, and the functions it calls
   in other packages. The map shows that `cart.Priciest` calls `money.Max`.
5. **+ plan slot.** A `plan` slot the model writes with `write_slot`. Its
   text is shown on every call.
6. **+ test gate.** A turn-end hook runs the tests when the model says it's
   done. While they fail, it sends the model back with the output.

A step only says which tools are on. Each case's `Setup` makes the copy and
points a shared workspace at it, and the tools, the repo map, the plan slot
and the gate all read the workspace. Before any case runs, the tools list
against the clean module, so a walk can show them, and a call is refused.

The test tool and the vet check run in a temporary copy, so they run with
`exec.Unconfined()` rather than a sandbox that would need to allow the Go
build cache. The test tool and the grader pass `-trimpath` to `go test`, so
two copies of the module share go's test cache. A package that passed in an
earlier case comes back cached.

## The table

On the scripted model CI runs:

```
$ make exercise
codefix: 8 cases
step           pass  change  usd/correct  sec/correct
read + edit    2/8           -            0.22
+ run tests    4/8   +2      -            0.58
+ vet on edit  5/8   +1      -            0.98
+ repo map     6/8   +1      -            0.73
+ plan slot    7/8   +1      -            0.64
+ test gate    8/8   +1      -            0.70
```

The scripted model has one habit for each step to fix. It fixes sum and
flaky on every step. Without the test output, it can't find the panicking
line, and it trusts the misled report. Without vet on edit, it changes
`money.Max` and stops, though `cart.go` no longer compiles. It looks for the
priciest bug in `report.go` without the repo map. It fixes one of two bugs
without a plan. And on the threshold task it changes the constant, which
breaks `TestThresholdIsTenDollars`, and calls it done until the gate sends
it back. So the numbers show the steps are wired, and say nothing about a real model.

## A live run

On Claude Haiku 5.5, on 2026-11-29. [WALK.md](WALK.md) is the recorded walk,
with every case's answer. `make walk-md LIVE=haiku` re-renders it from
`walk-haiku.json` with no model calls.

```
step           pass  change  usd/correct  sec/correct
read + edit    8/8           $0.0041      9.28
+ run tests    8/8   ~+0     $0.0028      6.84
+ vet on edit  8/8   ~+0     $0.0035      8.21
+ repo map     8/8   ~+0     $0.0033      10.59
+ plan slot    8/8   ~+0     $0.0037      9.50
+ test gate    7/8   ~-1     $0.0044      11.88

~ one run of a live model shows no spread, so the change may be noise. Running each case more than once measures it.
```

Haiku fixes all eight bugs from the first step, the three new ones
included. It reads the tests before it edits. The tests for maxok expect
`Max` to return `(int, bool)`, so Haiku changed all three files without
running anything. Running the tests cut the cost per fix by a third, as it
did on the first five tasks. Vet on edit added a little cost and no pass.
The steps after it added cost too.

On the test gate step, Haiku fixed maxok and then ran out of its 10 steps
before it answered. `eval.NoError` fails a case whose turn ended in an
error, so that case fails. Before #371, codefix had no `NoError`. A turn
that failed showed "(no answer)" and no reason. One earlier run on this
branch lost most of its cases that way, to HTTP 429 from the provider.

So no step can show what it adds here. [The hard tasks](#the-hard-tasks)
are bugs Haiku misses.

This is an earlier run, from before the model rules in [../README.md](../README.md#which-models-the-tables-run-on) (#454). Flash-Lite costs more per correct answer than Haiku and passes fewer cases, so its tables aren't rerun.

Gemini 3.5 Flash-Lite, each case once, with `make exercise
LIVE=gemini-flash-lite`, on 2026-11-30:

```
step           pass  change  usd/correct  sec/correct  reasoning/correct
read + edit    4/8           $0.0235      17.42        2404
+ run tests    4/8   ~+0     $0.0236      18.61        2227
+ vet on edit  3/8   ~-1     $0.0309      24.29        2574
+ repo map     3/8   ~+0     $0.0325      26.30        2860
+ plan slot    4/8   ~+1     $0.0261      19.54        2471
+ test gate    4/8   ~+0     $0.0256      19.17        2564
```

Flash-Lite fixes half the tasks on every step. Every miss, all 26 of them,
is a turn that ran out of its 10 steps, and the case line says so. No step
gives it room. Vet on edit and the repo map make each fix cost about a
third more, and the plan slot brings it back down. Each correct answer
costs about six times what it costs on Haiku, mostly in reasoning tokens.
The run cost $0.59.

A step's edits now share one vet run (#411). The table can't show what
that saves, since the case lines don't say how many edits each step sent.

## The hard tasks

Haiku fixes all eight tasks above on the bare step, so the hard ladder
(#455) runs the same six steps over 15 bugs it misses. They sit in
`hard_tasks.go`, in `testdata/billing`, an invoicing module of 14 packages
and about 2,200 lines. `make exercise LADDER=hard` runs them.

We picked them by failure, as research picked its hard questions. Two
drafts of 24 bugs each went to Haiku's bare step three times. The first
draft had bugs far from the symptom, reports that blame the wrong package,
decoys and bugs seen only at run time. Haiku fixed 0.88 of them, since
`search_files` finds most causes quickly. It missed fixes that have to
reach several files. So the second draft had more of those, plus reports
with two or three bugs in different packages, and Haiku fixed 0.64.

- **A change across files.** "An invoice for a customer in France, where we
  have no tax rate set up, goes out with no tax on it." `tax.Lookup` lost
  its `ok`. Haiku puts it back in `tax` and `invoice`, and misses the
  caller in `cmd/billctl`.
- **More than one bug.** "Since the last release, a few invoice lines and
  the tax on them come out a cent lower than they used to." Pricing,
  proration and tax each round down, each in a different form of code. In
  the probes Haiku never fixed all three.

The set holds 10 bugs Haiku fixed in some probe runs and 5 it fixed in
none. Three more it missed only by calling a tool that doesn't exist, so
we left them out. The table comes from new runs.

The cases share one workspace, so they run one at a time. A first probe
ran them with `PAR=4`, and the cases graded each other's edits. The
exercise now refuses `PAR` above 1 for codefix.

Claude Haiku 5.5, each case three times, with `make exercise LADDER=hard
LIVE=haiku REPEATS=3`, on 2026-12-02:

```
step           pass             change  usd/correct  sec/correct  tokens/correct
read + edit    6.7/15 (5-8)             $0.0270      34.87        244827
+ run tests    14.3/15 (13-15)  +7.7    $0.0107      14.13        97935
+ vet on edit  12.7/15 (12-13)  ~-1.7   $0.0143      18.22        131045
+ repo map     14.3/15 (14-15)  +1.7    $0.0127      17.53        115122
+ plan slot    14.0/15 (13-15)  ~-0.3   $0.0123      16.49        111552
+ test gate    14.7/15 (14-15)  ~+0.7   $0.0113      14.75        102963
```

The bare step fixes about 7 of 15. Running the tests adds about 8, and
each fix costs 60% less. With the test output, Haiku sees which test
still fails after its first change, and it finds the file it missed. On
the bare step, 22 of 25 failed turns ended with the tests still failing.
Haiku thought it was done.

Vet on edit costs about 2 cases. The cap of 10 steps ended 6 of its 7
failed turns, so vet's report on every edit uses up steps. The repo map
gets them back. The plan slot and the test gate move the table by less
than the spread. The run cost $3.10.

On the stand-in model the hard ladder climbs 3, 6, 8, 10, 13, 15, one
habit per step. Without a step's help it fixes every file but the last,
as Haiku does. `TestTheHardTasksClimb` checks it, and `scripted.go`
lists which task needs which step.
