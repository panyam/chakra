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
| + vote | around the turn | runs the question three times through `agent.Consensus`. A draft's vote is its final query's rows, so two drafts written differently agree when their rows do |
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

Gemini 3.5 Flash-Lite is the model this ladder is read on, as research's
is. Each case ran once, with `make exercise LIVE=gemini-flash-lite
FRONTIER=sonnet`:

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
Hugging Face at a pinned revision. It reads `california_schools` out of
BIRD's 800 MB zip with range requests, about 3 MB, and checks each file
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

## Run it

```
make exercise                                   # the scripted model
make exercise MODELS=haiku,sonnet CASES=1
make tui MODELS=haiku,sonnet                    # step through it
```
