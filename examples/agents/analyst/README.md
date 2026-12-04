# analyst

An agent that answers questions about a dataset by writing and running SQL,
then writes a short report (#356). Data analysis and report generation rank
just after coding in Anthropic's 2026 State of AI Agents report. This one
answers questions about Spoke, a year of a small city's bike share, from a
SQLite database that runs in the same process.

## The data

`testdata/spoke.sql` is the database: 25 stations, 60 bikes, 240 members,
2,461 trips and 90 repairs, all in 2025. `testdata/gen/main.go` writes it from
a fixed seed, so a rerun writes the same file:

```
go run testdata/gen/main.go > testdata/spoke.sql
```

The data is dirty the way real data is, in the style of BIRD's databases:

| what | where |
|---|---|
| codes stand for values | `bikes.kind` is `S`, `E` or `C`. `members.plan` is `A`, `M` or `S` |
| some codes are in the wrong case | a sign-up bug stored 31 plans as `a`, `m` or `s` |
| one column holds two date formats | March and April's trips came from an older system, written `DD/MM/YYYY HH:MM`. `strftime` returns NULL for them, and `LIKE '2025-04-%'` finds none |
| another date format | `members.joined` is `DD/MM/YYYY` |
| typed values | `repairs.issue` has `brakes`, `Brakes` and `brakes ` |
| a station with two ids | Kings Cross closed on 30 June and reopened the next day as a new station of the same name |
| districts with codes | `stations.district` is `OLD TOWN (OT)`, not `Old Town` |
| NULLs that mean something | a trip with no `member_id` is a walk-up rider, and one with no `end_station` is a bike never docked |
| money in cents | `trips.fare_cents` |

One tool reads it:

| tool | does |
|---|---|
| `run_sql(query)` | runs one SELECT or WITH on a read-only connection and returns up to 50 rows, with a note of how many it left out. Anything else is an error, and so is a query that runs past 5 seconds |

## The eval

Twenty questions in `cases.go`. Each has a gold query, and three scorers
grade the answer:

- **Rows** passes when the answer's last ```` ```sql ```` block returns the
  same rows as the gold query, in any order. This follows BIRD's execution
  accuracy, with two allowances. Numbers match to within 0.01, so `29.3` matches
  `29.34`. Extra columns are allowed too, so a count beside the station name
  still passes. An extra row fails.
- **Report** passes when the text outside the SQL states the answer, as a
  number to within 0.01, a number spelled out up to twenty, or the words.
- **NoError** fails a turn that errored, or whose last `run_sql` call failed.

The instructions ask for a final query that returns only the answer. Without
that line, Haiku answered every "which station" question with a query that
ranked all of them, and read the answer off the top row. It was right each
time, and Rows failed it each time.

## The steps

| step | hook | adds |
|---|---|---|
| run_sql | tools | the tool, and a prompt asking for the final query and a short report |
| + schema | turn start | the tables' `CREATE` statements, in the instructions |
| + sample rows | turn start | three rows of each table, every value of a text column with up to 20 of them, quoted so a trailing space shows, and the shapes the values of the others take, such as `9999-99-99 99:99:99 (2129 rows)` and `99/99/9999 99:99 (332 rows)` |
| + run check | turn end | runs the final query, and refuses an answer with no query, a query that fails, or one that returns nothing |
| + vote | around the turn | runs the question three times through `think.Consensus`. A draft's vote is its final query's rows, so two drafts written differently agree when their rows do |
| + frontier on split | around the turn | when no answer wins a majority, a bigger model answers the question instead |

The last two steps wrap the whole turn rather than hooking into it, so each
is an `eval.Driver` around `Consensus` (`docs/HOOKS.md`). The case's cost
counts every draft, and the frontier model's tokens at its own price.

The frontier step needs a second connection, the second entry of `MODELS=`.
Without one the step reports what to set and doesn't run:

```
make exercise MODELS=haiku,sonnet
```

## What each step changed

Claude Haiku 5.5, each case once, with `make exercise LIVE=haiku
FRONTIER=sonnet`:

```
step                 pass   change  usd/correct  sec/correct
run_sql              19/20          $0.0016      8.82
+ schema             19/20  ~+0     $0.0013      6.66
+ sample rows        20/20  ~+1     $0.0013      5.64
+ run check          20/20  ~+0     $0.0014      6.11
+ vote               20/20  ~+0     $0.0043      18.64
+ frontier on split  20/20  ~+0     $0.0043      19.16
```

Haiku passes 19 of 20 with the bare tool. It looks at the data before it
writes a query. It lists the tables, checks a column's distinct values, and
finds the second date format by itself. Its one miss is Kings Cross. It looks
the station up, takes the first id, and counts 92 trips of 104. The sample
rows don't show the second id, yet that step passed it once, which one run
can't tell from noise. What the steps change for Haiku is cost. The schema
and the samples save it the exploring, so each correct answer costs a fifth
less and takes a third less time. The vote triples the cost and changes
nothing, since Haiku's drafts agree.

An earlier draft of the eval had cleaner data, with codes but no wrong-case
codes, no second date format, no typed variants and no second Kings Cross.
Haiku passed 16 or 17 of 17 on every step. So the data got dirtier, and the
sample-rows step grew the value shapes.

This is an earlier run, from before the model rules in [../README.md](../README.md#which-models-the-tables-run-on) (#454). Flash-Lite costs more per correct answer than Haiku and passes fewer cases, so its tables aren't rerun.

Gemini 3.5 Flash-Lite, each case once, with `make exercise
LIVE=gemini-flash-lite FRONTIER=sonnet`:

```
step                 pass   change  usd/correct  sec/correct
run_sql              13/20          -            11.64
+ schema             14/20  ~+1     -            8.82
+ sample rows        16/20  ~+2     -            8.52
+ run check          16/20  ~+0     -            8.26
+ vote               19/20  ~+3     -            18.51
+ frontier on split  18/20  ~-1     -            20.47
```

The cost column is empty because the profile we ran with has no price for
Flash-Lite.

Flash-Lite's misses on the bare tool are mostly turns that end with no
answer at all. The schema and the sample rows cut those down, and each
correct answer takes less time as it explores less. Kings Cross fails on
every step before the vote, at 92 trips of 104, as it did for Haiku. The
vote passes it, along with the June trip length and the members with no
trips, and it doubles the time per correct answer.

The frontier step scored one less than the vote. One run can't tell that
from noise. Its two misses are an Old Town answer whose report left out
the number, and the June trip length, where all three drafts errored. A
vote with no finished draft fails the case rather than handing it on
(#410).

Gemini takes no seed, so its drafts run unseeded at its default
temperature. An earlier run sent one, Gemini refused every draft with a
400, and both vote steps scored 0 (#410).

## On the scripted model

CI climbs the ladder on `Scripted()`, a stand-in that knows each gold query
and has one habit for each step to correct. Without the schema it guesses a
`maintenance` table. Until it sees the values it writes `plan = 'S'` and
`LIKE '2025-04-%'`. It writes `EXTRACT(MONTH FROM ...)` until the run check
refuses it. It gets two questions wrong on one draft in three, including
Kings Cross by one id, as Haiku did. And on one question each draft is wrong
in its own way, so only the frontier fixes it:

```
step                 pass   change  usd/correct  sec/correct
run_sql              7/20           -            0.00
+ schema             9/20   +2      -            0.00
+ sample rows        15/20  +6      -            0.00
+ run check          17/20  +2      -            0.00
+ vote               19/20  +2      -            0.00
+ frontier on split  20/20  +1      -            0.00
```

That table shows the wiring works. Only a live run says what a step does for
a real model.

[WALK.md](WALK.md) is one recorded walk on Haiku, with Sonnet as the
frontier model, with every case's line and what each step adds. It was
recorded with `make record MODELS=haiku,sonnet`. Haiku passed all 20 on
every step, so no question split the vote and Sonnet never ran. The walk
cost $0.28. It re-renders from `walk-haiku.json` with no model calls:
`make walk-md MODELS=haiku,sonnet` in this directory.

## BIRD mini-dev

The same person wrote Spoke's traps and the steps that fix them. So a
second ladder runs the same six steps on traps someone else wrote: 20
questions from [BIRD mini-dev](https://huggingface.co/datasets/birdsql/bird_mini_dev)
(CC BY-SA 4.0), all on its `california_schools` database (#425). That
database has three tables and 89 columns: the state's school directory,
its free and reduced-price meal counts, and its SAT scores. Each question
goes to the model with BIRD's evidence hint, as BIRD scores it. A case
passes when its final query returns the gold query's rows, and a question
whose answer is one value is graded on the report too.

The data isn't committed. `make fetch-bird` downloads the questions from
Hugging Face at a pinned revision. It reads `california_schools` and
`thrombosis_prediction`, the hard slice's database, out of BIRD's 800 MB
zip with range requests, a few MB, and checks each file
against a pinned SHA-256. The files go in `~/.cache/chakra/bird` on Linux,
the user cache directory elsewhere, or `$BIRD_DIR`. CI caches them.

```
make fetch-bird
make exercise LADDER=bird MODELS=haiku,sonnet
```

Haiku 5.5 with Sonnet 5.5 as the frontier model, each case once, on
2026-11-30:

```
step                 pass   change  usd/correct  sec/correct
run_sql              18/20          $0.0026      10.03
+ schema             18/20  ~+0     $0.0024      8.49
+ sample rows        18/20  ~+0     $0.0038      7.73
+ run check          19/20  ~+1     $0.0034      8.14
+ vote               19/20  ~+0     $0.0117      23.04
+ frontier on split  20/20  ~+1     $0.0123      21.41
```

Haiku answers 18 of 20 with run_sql alone, as it does on Spoke. Its misses
are BIRD's kind of trap:

- **A percent written as a fraction.** BIRD's gold query for the Alusine
  question returns 70.15, and Haiku's returns 0.70. Haiku missed it on three
  of the six steps.
- **A grade span stored as a code.** "Kindergarten to 9th grade" is `K-9`
  in `GSserved`. On two steps Haiku looked for a spelled-out span, found
  nothing, and said so. The column has more than 20 values, so the sample rows show
  only their shapes, not `K-9`.
- **A definition the question leaves open.** On two steps of the charter
  question, Haiku counted a different set of active charters. On one step
  of an SAT question, it counted 143 open high schools with no test takers
  where the gold query counts 952, since it read "high school" more
  narrowly.

So the steps change little on this slice, about as on Spoke. The run cost
$0.69 in all. #425 expected a schema too wide to put in the prompt.
`california_schools` isn't one: its schema takes about 1,000 tokens and
the samples about 2,600.

On the scripted model the BIRD ladder climbs 0, 5, 16, 18, 19, 20.
`TestBirdStepsFixTheStandInsHabits` checks it. `birdHabit` in
`scripted.go` makes each question's habits from its gold query, since
nobody wrote them by hand.

## The hard BIRD slice

Haiku passes 18 of 20 on the bird ladder's bare step, so no step there can
show what it adds. The hard slice (#455) takes the questions Haiku gets
wrong. BIRD labels almost every mini-dev question "challenging", so the
label doesn't help. The first 20 usable questions of both `financial` and
`thrombosis_prediction` gave Haiku 0.82 pass@1, about as on
`california_schools`.

So we ran Haiku's bare step three times on all 85 usable questions of
`thrombosis_prediction`, a hospital's patients, their examinations and
their lab results. It passed 0.84 of them. We read why it missed each of
the 24 it missed at least once. 17 misses were the model's: a wrong
number, the wrong patient, ten rows where the question asks for one, or
columns the question didn't ask for. The slice is those 17. We left out 7
whose misses came from the case: right numbers in another shape or with
other labels, an age cutoff the question lets you read two ways, a
rounding difference, a date format, and a gold query that timed out.

A question chosen because Haiku missed it once looks harder on the runs
that chose it than it is. So the table below comes from new runs.

Haiku 5.5 with Sonnet 5.5 as the frontier model, each case three times,
with `make exercise LADDER=bird-hard MODELS=haiku,sonnet REPEATS=3`, on
2026-12-02:

```
step                 pass           change  usd/correct  sec/correct  tokens/correct
run_sql              9.0/17 (8-10)          $0.0044      19.31        30194
+ schema             7.0/17 (6-8)   ~-2.0   $0.0058      25.05        38803
+ sample rows        6.0/17 (6-6)   ~-1.0   $0.0078      24.20        58760
+ run check          5.0/17 (4-6)   ~-1.0   $0.0111      32.50        85109
+ vote               7.3/17 (7-8)   +2.3    $0.0224      66.07        172411
+ frontier on split  7.0/17 (6-8)   ~-0.3   $0.0290      71.86        188420
```

On these questions the steps cost Haiku cases. The bare step passes about
half. The schema, the sample rows and the run check each lose about one
more, and the run check's row passes 5. The vote wins two back, and
escalating to Sonnet adds nothing. Each correct answer costs six times as
much at the last step as at the first.

The runs we read lose cases in two ways.

- **The context changes the reading.** One question asks how often lactate
  dehydrogenase stays normal for inpatients and outpatients. The gold
  query counts lab tests. The bare step counted tests too, and passed all
  three runs. After the sample rows, Haiku counted patients on every run,
  258 inpatients where the gold has 4,881. The question allows both
  readings, so part of this loss is Haiku picking the reading the gold
  didn't.
- **The extra context leads it off.** On the question of the youngest age
  at a high anti-RNP reading, the bare step answered 18 on every run. From
  the schema step on, its query returned no rows or NULL, and once it ran
  out of its 12 steps. On a percentage of SLE diagnoses, the bare step
  passed two of three runs, and the run check's runs gave 50, 50 and
  37.5, against 57.14.

Three questions get the same wrong answer on most runs of every step,
such as 72.73% for 75% female. No step here changes how Haiku reads
those three.

So on Haiku, analyst's steps change little on the first slice and cost
cases on this one. A step that only adds context gives Haiku more to
misread.

On the scripted model the hard ladder climbs 0, 12, 12, 14, 16, 17, and
`TestBirdHardStepsFixTheStandInsHabits` checks it. Its gold queries name
no places in quotes, so the stand-in's sample-rows habit doesn't fire.

## Run it

```
make exercise                                   # the scripted model
make exercise MODELS=haiku,sonnet CASES=1
make exercise LADDER=bird-hard MODELS=haiku,sonnet REPEATS=3   # the hard BIRD slice, after make fetch-bird
make tui MODELS=haiku,sonnet                    # step through it
```
