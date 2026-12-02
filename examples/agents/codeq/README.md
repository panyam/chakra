# codeq

An agent that answers questions about Go code through a tool server over MCP
(#351). It works like Declaire's agentbench chakra arm, which runs
`agentchat exec` with only Declaire's tools. Here the tool server is
`cmd/codeserver`, a small MCP server that indexes two modules in `testdata`,
so CI needs no Declaire checkout. The shop module has nine packages. Its
call chains run up to three hops deep, from `api.Handle` through `checkout.Run`
and `orders.Place` to `journal.Post`.

## The tool server

`codeserver -root testdata` reads `example.com/shop` and `example.com/ledger`
with `go/parser` and serves five read-only tools over stdio:

| tool | answers |
|---|---|
| `packages` | the packages of a module |
| `imports` | what one package imports |
| `importers` | what imports a package, from every module |
| `find` | the qualified name of a function or type, and where it's declared |
| `callers` | what calls a function, from every module |

Each tool answers one row per line. A row is an import path, or an import
path, a dot and a name, such as `example.com/shop/orders.Place`. An import
that only `_test.go` files make ends in ` (test files only)`. `callers` needs
a qualified name and refuses a bare one, such as `Save`.

The ladder builds the server, starts it as its own process and connects
through `agent.ClientSource`, so every run goes through the server's public
MCP surface. `Ladder` returns a `stop` that closes the client, which stops
the process.

## The eval

Twenty questions in `codeq.go`, shaped like Declaire's bench families, each
with a tag: definition, imports, reverse hop, negation, callers or
multi-hop. Each expects a set of rows. `eval.Rows` checks that every expected
row is present and no other row the index knows. `eval.NoError` checks that
any tool error was recovered by a later call to the same tool. These trip a
model:

- **Scoping.** "Which packages in example.com/shop import
  example.com/ledger/journal?" `importers` also returns
  `example.com/ledger/audit`, from the other module.
- **Lookalikes.** Both modules declare a `Format`. Asked for ledger's, `find`
  returns both, and a model that mentions the shop's fails.
- **Test files.** "...counting only non-test files?" `importers` returns
  `example.com/shop/payments` marked `(test files only)`.
- **A bare name.** "Which functions call Save from
  example.com/shop/internal/db?" `callers("Save")` is refused until the
  model qualifies the name, with `find` or by itself.
- **Negation.** "Which packages in example.com/shop import nothing from
  example.com/ledger?" No tool answers it directly. The model has to read
  every package's imports and leave the users out.
- **Multi-hop.** "Which functions call `db.Save`, directly or through other
  functions?" `callers` gives one hop, so the model has to call it again on
  each caller until nothing new turns up. Eight questions are multi-hop.
  Some pass through the other module, as `refunds.Issue` reaches
  `journal.Post` through `ledger/audit.Replay`. One mixes in the lookalike,
  since `receipt.Print` calls both `Format`s.

`TestImportAnswersAgreeWithGoList` re-derives the import questions' rows with
`go list`. `TestQuestionAnswersMatchTheIndex` walks the index to re-derive
the multi-hop and negation answers. So no answer can drift from the fixture.

When an answer has lines holding a row and nothing else, `eval.Rows` grades
those lines, so a list followed by "audit imports it too, but it's in the
ledger module" grades the list. Two mentions never count as wrong answers: a
row the question names, and the package of a wanted function.

## The steps

1. **tools only.** The model, a two-line prompt, and the five tools.
2. **+ instructions.** Which tool answers what, and the two scoping rules:
   leave out other modules when a question says "in <module>", and test-only
   rows when it says "non-test".
3. **+ stuck policy.** `agent.NewStuckDetector` with its default `StuckNote`.
   When the model repeats a call, the next model call carries a note saying
   so.
4. **+ answer check.** A `TurnEnd` hook that refuses an answer unless every
   line is a row the index knows, and sends the model back for rows alone.
5. **+ routing.** A request-scope `StepStage` reads the question and names
   its tag from the wording (`route.go`). It adds that tag's note to each
   model call. The multi-hop note says to repeat the lookup on every new
   row, to walk through the other module, and to filter only in the answer.
   The note goes to one call at a time and never joins the record.
   `TestRouteNamesEachQuestionsTag` checks the router against every
   question's tag.

## The table

On the scripted model CI runs:

```
$ make exercise
on scripted
codeq: 20 cases
step            pass   change  usd/correct  sec/correct
tools only      4/20           -            0.00
+ instructions  9/20   +5      -            0.00
+ stuck policy  10/20  +1      -            0.00
+ answer check  12/20  +2      -            0.00
+ routing       20/20  +8      -            0.00
```

The scripted model copies Haiku's habits, one for each step to fix. It keeps
every row a tool returns, so it names both `Format`s. It repeats a refused
`callers` call. And it answers some questions in prose, such as a negation
that names the packages it left out as well. On a multi-hop question it
stops after one hop, until the routing step's note tells it to walk. So the
numbers show the steps are wired, and say nothing about a real model.

## A live run

On Claude Haiku 5.5, with `REPEATS=3`, on 2026-11-27. Each case ran three
times. The pass column shows the mean, with the lowest and highest run in
brackets. A `~` marks a change whose runs overlap the step before's.

```
$ make exercise LIVE=haiku REPEATS=3
step            pass             change  usd/correct  sec/correct
tools only      12.3/20 (11-14)          $0.0011      6.75
+ instructions  13.3/20 (12-15)  ~+1.0   $0.0011      6.25
+ stuck policy  14.0/20 (13-16)  ~+0.7   $0.00099     5.80
+ answer check  19.0/20 (18-20)  +5.0    $0.0011      5.96
+ routing       19.3/20 (19-20)  ~+0.3   $0.0014      9.49

~ this step's runs overlap the step before's, so the change is within the spread.
```

Only the answer check moves the table. The middle two steps sit inside each
other's spread, as they did on the fifteen-question eval, where the
answer check took Haiku from 10 to 14 on two days.

- **tools only.** Both lookalike questions fail on every run. Haiku gives
  the right `Format` and then mentions the other module's. Four of the eight
  multi-hop questions fail on every run. Many of those answers name the right
  functions in prose, such as "`checkout.Run` calls `receipt.Print`, which
  calls `Format`", and no line holds a row alone.
- **+ answer check.** Sent back for rows alone, Haiku passes the multi-hop
  questions too. So Haiku walks the hops without help. The multi-hop cases
  failed on how the answer was written.
- **+ routing.** Routing can gain about one case at most here, and it
  gained 0.3. The one case left is "Which packages in example.com/shop
  depend on example.com/ledger/money only through other packages". Two of
  three runs miss `payments`, which imports money in a test file only and
  reaches it through `journal`. The step costs 30% more per correct answer
  and takes 60% longer, since the walk makes more calls.

The first routing note did worse. It said to keep rows from every module
while walking, and Haiku walked into the standard library. `imports` refused
`errors` and `fmt`, and `eval.NoError` failed those cases. Routing as the
last step scored 14.0, a drop of 5.7 that the repeats resolve. Placed before
the answer check, it scored 11.3, a drop of 2.7. The note now says to walk
only `example.com/` rows, with one tool, and to look up a hop's rows in one
step.

[WALK.md](WALK.md) is one recorded walk on Haiku, with every case's line and
what each step added. In that walk the steps passed 10, 14, 13, 19 and 19,
and it cost $0.090. It re-renders from `walk-haiku.json` with no model
calls: `make walk-md LIVE=haiku` in this directory.

Gemini 3.5 Flash-Lite passed 12 and 13 of 15 on the first two steps of the
fifteen-question eval in one run, and failed every multi-hop case. Its later
steps hit the free tier's limit of 500 requests a day, so they have no
numbers here. It may leave routing more room than Haiku does.

The first version of this eval had ten questions over a smaller fixture.
Haiku and Sonnet passed all ten with tools alone, so no step could show a
gain (#365). The lookalike `Format`, the negation and the multi-hop
questions are the cases that make Haiku fail.

Set `CASES=1` to print each failing case with its scores and the model's
answer.

## How hard the model thinks

A first draft might need little thought, and a repair after a refused answer
more. `make exercise LADDER=effort` runs a second ladder over the full agent,
every step above, with one effort policy per step (#375). A request stage sets
each call's `GenerationParams.Effort`, and the provider sends it as the
vendor's own field. Each step replaces the policy before it, so a row compares
two policies.

- **connection's effort.** No policy, so the connection's `reasoningEffort`
  applies. The profile sets `medium` for Gemini and nothing for Haiku.
- **effort minimal, low, high, max.** The same level on every call. The
  ladder gives a row to each of these levels the connection sends (#403). A
  `gemini` connection sends minimal, low and high. An `anthropic` connection
  runs on Anthropic's SDK, as it does in agentchat, and sends low, high and
  max.
- **high on repair.** Low until the answer check refuses an answer in the
  turn, then high.
- **effort by tag.** A `connection.TableRouter` picks each question's level
  by its tag, from rows an earlier run recorded (#416). The rows are in
  `testdata/effort-rows.json`, one per fixed-level step and tag, written by
  `make exercise LADDER=effort ROWS=<file>`. They come from another run than
  the one they steer, so the step isn't graded on the answers it learned
  from. A tie in pass rate goes to the cheaper level.

The first step stops the ladder with one error if the connection doesn't
send both low and high.

On Gemini 3.5 Flash-Lite, three runs of each case, on 2026-11-29:

```
$ make exercise LADDER=effort LIVE=gemini-flash-lite REPEATS=3
step                 pass             change  usd/correct  sec/correct  reasoning/correct
connection's effort  20.0/20 (20-20)          -            5.38         1308
effort minimal       11.0/20 (11-11)  -9.0    -            6.06         0
effort low           11.7/20 (11-12)  ~+0.7   -            5.81         0
effort high          19.3/20 (19-20)  +7.7    -            6.77         1981
high on repair       11.0/20 (10-12)  -8.3    -            6.56         136

~ this step's runs overlap the step before's, so the change is within the spread.
```

- **minimal and low.** Gemini reported no reasoning tokens at either level.
  Minimal failed the same nine cases in all three runs. Eight are multi-hop
  questions, which need a walk, and the ninth is the negation question.
- **medium and high.** Both pass nearly every case. High spends half as
  many reasoning tokens again per correct answer, and gains nothing on this
  eval.
- **high on repair** scored with low. The answer check refuses an answer
  that isn't rows from the index. A multi-hop answer with too few rows
  passes it, so the repair never reaches the cases low loses. On this eval
  Gemini needs the thinking on its first draft.

The profile gives Gemini no price, so the dollar column is empty.

The effort-by-tag step, on Flash-Lite, three runs of each case, on
2026-11-30, with rows from an earlier three-run pass:

```
$ make exercise LADDER=effort LIVE=gemini-flash-lite REPEATS=3
step                 pass             change  usd/correct  sec/correct  reasoning/correct
connection's effort  19.7/20 (19-20)          $0.0052      5.59         1371
effort minimal       11.0/20 (11-11)  -8.7    $0.0030      5.84         0
effort low           11.3/20 (11-12)  ~+0.3   $0.0029      5.63         0
effort high          20.0/20 (20-20)  +8.7    $0.0070      6.86         2033
high on repair       11.3/20 (11-12)  -8.7    $0.0036      6.29         294
effort by tag        19.7/20 (19-20)  +8.3    $0.0051      5.49         1341
```

In the rows, low passed every definition, imports, reverse-hop and callers
question with no reasoning tokens, and failed every multi-hop and negation
one. High passed 21 of 24 multi-hop cases. So the router asks for low on the
first four tags and high on the last two.

- **Against effort high,** effort by tag passes within a case, 19.7 against
  20, at about three quarters of the cost per correct answer and two thirds
  of the reasoning tokens.
- **Against the connection's medium,** it changes almost nothing: the same
  pass rate, and within 3% on cost and reasoning. On this eval medium
  already thinks hard only where it needs to. A router that picks per tag
  earns its keep when the fixed default is high, or on a model whose
  medium overthinks the easy questions.

The rows' run scored minimal 11.0, low 11.0 and high 19.0, within a case
of this run's fixed-level steps. The two runs cost $1.31 and $1.36.

On Haiku, three runs of each case, on the same day:

```
$ make exercise LADDER=effort LIVE=haiku REPEATS=3
step                 pass             change  usd/correct  sec/correct
connection's effort  19.3/20 (19-20)          $0.0014      10.78
effort low           19.0/20 (19-19)  ~-0.3   $0.0013      9.91
effort high          19.0/20 (19-19)  ~+0.0   $0.0017      12.61
effort max           16.0/20 (15-17)  -3.0    $0.0086      68.37
high on repair       19.3/20 (19-20)  +3.3    $0.0015      10.96

~ this step's runs overlap the step before's, so the change is within the spread.
```

Anthropic counts thinking inside output tokens and reports no separate
count, so the table has no reasoning column.

- **low, high and the default** score the same. Low is the cheapest and
  the fastest per correct answer. The one case every step misses is the
  "only through" package question, which loses example.com/shop/payments.
- **max** lost three to five cases a run, all multi-hop, and most ended
  with no answer. It also cost six times as much per correct answer, and
  took six times as long. A probe of one of those cases at max used seven
  of the turn's eight steps, since it ran one more lookup after the answer
  check refused its first answer. Its last call wrote 11326 output tokens,
  against the profile's cap of 16000. A case that needs one more lookup
  runs out of steps.

The first Haiku run hit a provider bug at max. Haiku spent a whole reply
thinking and wrote no text, and the answer check asked again. The empty
reply went back with no content, and the API answered HTTP 400. Both
Anthropic providers now leave such a reply out.

## Splitting the question

At minimal effort, Flash-Lite answers a multi-hop question after one
lookup. #423 tests whether code can walk the hops instead. Two split steps
follow `effort minimal` in the effort ladder (`split.go`).

One plan call reads the question, with no tools and a JSON schema. It
answers `answer` when one lookup will do. Otherwise it answers `split`, with
smaller questions and how their rows combine:

- `each` walks. Code asks the second question about every new row,
  such as "Which functions call {row}?", until no new row comes back.
- `union` keeps the rows of every part, and `minus` drops the later
  parts' rows from the first's.
- `within` keeps one module's rows.

Each smaller question gets its own plan, two levels deep at most. Code runs
the leaves through the full agent at minimal effort, and their answer check
also takes "none", so a walk's dead end costs one call. The second step
makes its plan calls at high and everything else at minimal. Its row shows
whether the plan or the walk fails.

On Flash-Lite, three runs of each case, on 2026-12-02, with the other rows
as above:

```
$ make exercise LADDER=effort LIVE=gemini-flash-lite REPEATS=3
step                  pass             change  usd/correct  sec/correct  reasoning/correct
connection's effort   19.7/20 (19-20)          $0.0053      5.70         1375
effort minimal        11.0/20 (11-11)  -8.7    $0.0030      6.03         0
split at minimal      14.7/20 (14-15)  +3.7    $0.0038      9.56         0
split, plans at high  16.7/20 (16-17)  +2.0    $0.0143      19.46        4397
effort high           19.7/20 (19-20)  +8.3    $0.0067      6.58         1840
```

- **The walk works.** The five "directly or through" questions passed 14
  of 15 runs at minimal, with no reasoning tokens. Every one failed in
  `effort minimal`.
- **"Only through" fails in the plan.** At minimal, the three "only
  through" answers named none of the rows they want, in every run. At high, the plan walks
  but often leaves out the minus, so the answer keeps the direct callers.
  It passed 2 of 9 runs. The negation question failed the same way at
  both levels.
- **A one-hop question got worse.** At minimal, "Which functions in
  example.com/shop call journal.Post?" failed in 2 of 3 runs. It passed
  every run of `effort minimal`.
- **Cost.** Split at minimal costs about a quarter more per correct answer
  than minimal alone, and a bit over half of what high costs. Planning at high
  costs twice what high does, so high effort on the whole turn is better.

The first runs scored 11.0 on both steps, for two reasons. The schema let
Flash-Lite leave `how` out, so no walk ran, and the code now walks any
split with a `{row}` part. The plan also wrote hops such as "what calls
{row}", and the leaf answered with the caller's package rather than the
function. The plan prompt now asks for full questions that name their
rows, and says "only through" is a minus.

## On small local models

The thinking mission (#395) calibrated codeq's "+ instructions" step on Qwen3
with thinking off, 16 runs of each question, on 2026-11-30 (#385):

```
$ make calibrate K=16 PAR=2 STEP='+ instructions' LIVE=qwen3-1.7b,qwen3-4b,qwen3-8b,qwen3-14b
model       cases  pass@1  pass@4  pass@16
qwen3-1.7b  20     0.30    0.34    0.35
qwen3-4b    20     0.50    0.52    0.55
qwen3-8b    20     0.50    0.50    0.50
qwen3-14b   20     0.57    0.60    0.60
```

From 4B up, every size passes the callers and reverse-hop questions, which
need one or two lookups. None passes the multi-hop questions: pass@16 is 0.00 or 0.12 at
every size, about what pass@1 is. The models answer after a call or two,
about 100 output tokens, and don't walk the hops. So more samples don't help
here, and search has nothing to pick from. A step where code walks the hops
fits instead. The split steps above test that on Flash-Lite (#423).

## Chatting with it

`make chat LIVE=sonnet`, in this directory, opens agentchat with the last step's
instructions and codeserver attached. The stuck policy, the answer check and the
router are code, so the chat runs without them.
