# wordprob

50 grade-school word problems from GSM8K, each with one numeric answer that
code checks exactly. It's the first task of the thinking mission (#395). Its
ladder starts from the bare model and adds one primitive per step. It adds
chain of thought, then a vote, then the same vote with each draft's
arithmetic checked, then a calculator tool under the vote, then three
searches over lines of working. Other ladders try a primitive against chain
of thought on its own, such as least-to-most below.

Before anything gets built on a task, the mission measures whether search can
help on it at all (#385). A model asked the same question 16 times, with
sampling on, gets some questions right every time, some never, and some only
now and then. pass@1 is the share it gets right in one try. pass@16 is the
share it gets right in at least one of 16. A wide gap says the right answer
is among the model's samples, so voting, checks or search can find it. A
narrow gap says the model needs a tool or more knowledge instead.

```
make calibrate K=16 STEP='+ chain of thought' LIVE=qwen3-1.7b,qwen3-4b,qwen3-8b,qwen3-14b
```

`make calibrate` runs a step K times per case on each connection, with the
steps before it applied, and prints
pass@1, pass@4 and pass@16. It estimates each from all 16 runs, with the
unbiased estimator from the Codex paper (`eval.PassAtK`). The connections
are llama.cpp servers, one per model, set up below.

## What the calibration found

#385 ran these calibrations before the ladder had its answer-only step. Its
prompt is the one the chain-of-thought step uses now, so the commands below
name that step. Qwen3 with thinking off, on llama.cpp, Q4_K_M weights except
1.7B's Q8_0, 16 runs of each problem, on 2026-11-30:

```
$ make calibrate K=16 PAR=4 STEP='+ chain of thought' LIVE=qwen3-1.7b,qwen3-4b,qwen3-8b,qwen3-14b
model       cases  pass@1  pass@4  pass@16  tokens/run  out/run  sec/run
qwen3-1.7b  50     0.80    0.89    0.92     287         169      3.4
qwen3-4b    50     0.91    0.98    1.00     301         182      4.8
qwen3-8b    50     0.96    1.00    1.00     347         229      6.8
qwen3-14b   50     0.97    1.00    1.00     281         163      8.0
```

Qwen3 solves most of these problems with thinking off. From 4B up, every
problem is solved at least once in 16 tries, so a primitive that picks the
right sample could close the gap, but the gap is small: 9 points at 4B, 4 at
8B. Only 1.7B has much room. It misses 20% in one try and 8% in 16, so
sampling recovers about three fifths of its misses. The harder set below gives
the larger sizes room too.

## The harder set

The `math` ladder runs the same steps over 50 problems from MATH at levels 3
to 5
(`testdata/math.jsonl`, see `testdata/SOURCES.md`). Each has an integer
answer, and the same scorer checks it. Solutions run longer here. These first runs
capped replies at 2048 tokens rather than 1024. The same setup, on
2026-11-30:

```
$ make calibrate K=16 PAR=4 LADDER=math STEP='+ chain of thought' LIVE=qwen3-1.7b,qwen3-4b,qwen3-8b,qwen3-14b
model       cases  pass@1  pass@4  pass@16  tokens/run  out/run  sec/run
qwen3-1.7b  50     0.54    0.73    0.88     1113        949      11.5
qwen3-4b    50     0.64    0.79    0.88     1069        905      17.0
qwen3-8b    50     0.67    0.78    0.86     1146        982      31.5
qwen3-14b   50     0.73    0.83    0.88     1047        883      83.9
```

Every size now has a gap. pass@1 climbs with size, from 0.54 to 0.73, but
pass@16 sits at 0.86 to 0.88 for all four. Six or seven problems are never
solved at any size. So a primitive that picks the right sample could take
1.7B to about the same ceiling as 14B. Counting the 16 runs of each problem:

```
model       always  sometimes  never
qwen3-1.7b  12      32         6
qwen3-4b    19      25         6
qwen3-8b    21      22         7
qwen3-14b   27      17         6
```

1.7B gets 32 problems right only some of the time. A vote, a check or a
search can work on those 32. 14B leaves 17. On this machine 1.7B also
answers about seven times faster than 14B, so it can try a problem several
times while 14B tries it once.

A rerun on 1.7B on 2026-12-01 counted the replies that hit `maxTokens`. 125
of the 800 stopped at 2048 tokens. So the connections now cap replies at 4096,
and #447 ran 1.7B again on 2026-12-02 to see what the cap had cost:

```
$ make calibrate K=16 PAR=4 LADDER=math STEP='+ chain of thought' LIVE=qwen3-1.7b
cap   pass@1  pass@4  pass@16  always  sometimes  never  cut  out/run  sec/run
2048  0.56    0.73    0.90     15      30         5      125  949      11.5
4096  0.56    0.77    0.90     11      34         5      12   1040     15.8
```

At 4096, most of the replies the old cap stopped now finish, and most of them
finish wrong. pass@1 doesn't move, and neither does pass@16. pass@4 rises 4
points, about the spread between two runs at the same cap. The five problems
it never solves average 1,000 to 2,600 output tokens a reply, well under the
cap, so the model misses them rather than running out of room. A reply that
runs past 2048 tokens is usually a solution that has gone wrong and keeps
going. The 2048 table above stands for 1.7B, and the larger sizes weren't
rerun, since they wrote about as many tokens per reply.

Each reply costs about 10% more output and 35% more time at 4096. MATH runs
still need the higher cap, so that a missed problem is the model's miss and
not a cut.

## What each step adds

On 1.7B, each case three times, on 2026-12-01:

```
$ make exercise LIVE=qwen3-1.7b REPEATS=3
step                pass             change
bare                8.3/50 (7-9)
+ chain of thought  39.0/50 (39-39)  +30.7
+ vote              42.0/50 (42-42)  +3.0
+ checked steps     37.0/50 (37-37)  -5.0
```

The table leaves out the time column. A 14B calibration from another session
shared the GPU for the middle two rows, so their times aren't comparable.

- **bare.** Asked for the answer alone, 1.7B gets about one problem in six.
  Sampling doesn't help it much. `make calibrate K=16 STEP=bare` gives
  pass@1 0.19 and pass@16 0.24, so the right answer is rarely among its
  samples.
- **+ chain of thought.** Writing out the working adds about 31 problems. That
  matches the calibration above, which measured pass@1 0.80 with this prompt.
- **+ vote.** Five draws per problem, and the most common number wins. It adds
  3 problems over chain of thought. A first run with chain of thought scored 40
  (39 to 42), so the vote sits at the top of chain of thought's range rather
  than clearly above it. The calibration said sampling could recover up to
  about three fifths of the misses (pass@16 0.92), and a five-draw majority
  recovers about a quarter. In this run every repeat drew with seeds 0 to 4,
  and llama.cpp honours the seed, so all three repeats drew the same samples
  and the spread came out zero. Each repeat now draws its own seeds (#20).
  Three runs of the vote alone on a one-slot server passed 42, 38 and 43,
  with 7 problems solved only some of the time:

  ```
  $ make calibrate K=3 STEP='+ vote' LIVE=qwen3-1.7b
  model       cases  pass@1  pass@3  always  sometimes  never  cut
  qwen3-1.7b  50     0.82    0.88    37      7          6      0
  ```

  So the vote's range, 38 to 43, overlaps chain of thought's, and five draws
  haven't been told apart from one.
- **+ checked steps.** Under the vote, the calc tool drops the score by 5.
  It lost 7 problems and gained 2. Replays of the earlier run, with calc but no vote,
  show why. The misses are setup errors, and the arithmetic was right. On the
  Dana problem, the model took her skipping speed as her running speed, and
  in five of six runs it didn't call the tool at all. On the Melanie problem,
  it sent an equation with an unknown to calc, got an error, and solved it by
  hand. So on 1.7B the tool fixes no mistakes the model was making, and the
  longer prompt and tool schema seem to hurt its reasoning.

The calc tool only runs arithmetic. It takes numbers, `+ - * /`, unary minus
and parentheses, and refuses anything else, so each result it returns is a
step that code checked.

## A vote that checks its drafts

`+ checked vote` draws the same five drafts as `+ vote`, with the same
seeds (#453). Code checks every equation in each draft with calc's
evaluator. A draft whose arithmetic fails doesn't count, and the number the
most checked drafts give wins. When no draft passes, the plain vote decides.
It costs no extra model call.

On 1.7B, three times, on one 4-slot server, on 2026-12-02. A run that
counted a failed draft as half a vote scored the same:

```
$ make calibrate K=3 PAR=4 STEP='+ checked vote' LIVE=qwen3-1.7b
step            pass@1  pass@3  always  sometimes  never  tokens/run  out/run  sec/run
+ vote          0.81    0.86    37      6          7      1404        817      9.0
+ checked vote  0.81    0.86    37      6          7      1434        842      8.7
```

It ties the vote on every problem. The check has almost nothing to throw
out. Of the vote's 29 wrong answers in #388's run, 17 hold equations the
check can evaluate, and all but one of those hold up. The other 12 write
their working in prose or LaTeX, which the check skips. So 1.7B's wrong
drafts mostly have the right arithmetic for the wrong setup, as #445 found
under the calc tool. A check that would help has to read the setup, and
arithmetic can't.

## Search against the vote

The last three steps run `think.Search` (#388, #392). The model writes the
solution one line at a time, proposing three next lines from each partial
solution. Code checks every equation in a line with calc's evaluator and
throws out a line whose arithmetic is wrong. Lines that computed the same
numbers in the same order merge.

- **+ beam search** has the model judge each line yes or no, and a
  partial solution scores the share of its lines judged right. It keeps the
  best two partial solutions at each level.
- **+ best-first** scores lines the same way, and always extends the best
  partial solution at any depth.
- **+ MCTS** makes no judge call. Each round walks down the tree by UCT,
  expands one node, and finishes one partial solution with the
  chain-of-thought prompt. That rollout is worth 1 when all its arithmetic
  holds and its answer leads the rollouts so far, ½ when only the
  arithmetic holds, and 0 otherwise, so branches whose rollouts agree get
  more visits. The answer leads the rollouts' tally, weighted by value. A
  problem gets 8 rollouts.

Beam search and best-first get at most 30 judged lines, and a search with
no answer by then finishes its best partial solution in one more call.

On 1.7B, each step three times, on one 4-slot server, on 2026-12-01. The
vote's row is from #388's run, since the vote doesn't use the step prompt:

```
$ make calibrate K=3 PAR=4 STEP='<step>' LIVE=qwen3-1.7b
step           pass@1  pass@3  always  sometimes  never  tokens/run  out/run  sec/run
+ vote         0.81    0.86    37      6          7      1404        817      9.0
+ beam search  0.65    0.80    26      14         10     11194       1280     33.3
+ best-first   0.62    0.78    21      18         11     12649       1435     36.0
+ MCTS         0.73    0.84    31      11         8      7674        1811     43.1
```

MCTS does best of the three searches on the fewest tokens. It beats beam
search by at least two runs on 3 problems and loses on none. But it still
does worse than the vote, on 5 problems against 1, and spends about five
times the tokens. All three score below chain of thought alone, which
passed 0.78 in the ladder above.

#388's first runs of beam search and best-first scored 0.59 and 0.58. Their
step prompt showed an example equation, "16 - 3 - 4 = 9", taken from the
first problem in the set. 1.7B copied it as the first line of other
problems in about one run in six, and the arithmetic check passed it,
since the arithmetic is right. Half or more of those runs failed. The
prompt now asks for numbers from the problem and shows no example, and no
run above copies one.

What still goes wrong, from the failures we read rather than a replay:

- **A wrong first line commits every branch under it.** On the robe
  problem (2 bolts of blue, half that much white), the first line sets up
  x for the blue fiber, and the rollouts carry the algebra on to "3x/2".
  On the Gunter problem, the first line reads "20 more than half the first"
  as x + 20. Chain of thought gets both right. A line-at-a-time search
  commits to its first line before it can see where the line leads.
- **The checks can't see setup errors.** The 1.7B judge said
  "3 sprints × 60 meters = 180 meters" was right on the James problem,
  where the answer is 540. MCTS uses no judge, and its arithmetic check
  passes a wrong setup with right arithmetic. #445 found setup errors are
  most of 1.7B's misses.
- **Beam search and best-first throw away agreement.** A merge drops the
  second branch that reached the same working, instead of counting it in
  that working's favor. MCTS counts agreeing rollouts, and that's likely
  most of its lead over the other two.

The judge takes most of beam search's and best-first's tokens. Each
judgement resends the problem and every line so far. MCTS's tokens go to
its 8 rollouts and the expansions above them.

So on GSM8K, searching over 1.7B's own lines doesn't beat a plain vote.
The checkable part, arithmetic, is not where 1.7B goes wrong. The next
thing to try kept what the vote and MCTS do well: draw whole
chain-of-thought solutions, check them, and count agreeing answers. That's
the checked vote above, and it ties the plain vote.

## Breaking the problem down

Least-to-most prompting splits a problem into smaller questions and answers
them in order, each with the earlier answers in view (#390). `LADDER=decompose`
compares it with chain of thought on GSM8K, and `LADDER=math-decompose` does
the same on MATH. They get their own ladders because a step's driver replaces
the one before it, so a decompose step in the main ladder would end the vote.

The `+ decompose` step makes one call that lists up to five smaller questions.
Then one conversation asks them in order and asks the problem last. The
solving turns keep chain of thought's prompt, so the breakdown is the only
difference. With no list to read, it asks the problem in one turn.

On 1.7B, each case three times, on 2026-12-01:

```
$ make exercise LADDER=decompose LIVE=qwen3-1.7b REPEATS=3 PAR=4
step              pass             change  tokens/correct
chain of thought  39.7/50 (38-42)          366
+ decompose       33.0/50 (32-34)  -6.7    2876

$ make exercise LADDER=math-decompose LIVE=qwen3-1.7b REPEATS=3 PAR=4
step              pass             change  tokens/correct
chain of thought  27.0/50 (22-30)          1956
+ decompose       26.0/50 (22-31)  ~-1.0   15937
```

Decompose costs about eight times the tokens per correct answer on both sets.
It loses about 7 problems on GSM8K and ties on MATH. On GSM8K it lost 6
problems that chain of thought solved at least twice in three, and gained 1.
In the lost runs we read, a wrong sub-answer carried through to the end. On the
Janet problem the model answered "eggs for muffins: 3" where the problem says
four. On the James problem the last answer repeated one sub-total, 180 meters,
where the question asked for the week's 540. So on 1.7B, more turns give a
mistake more places to start, and nothing checks a sub-answer before the next
turn uses it.

Seven of the 300 runs first failed on "server closed idle connection" from
llama-server, five of them in the decompose step, which makes about four
times as many calls. The tables above rerun those seven from the journal
(#449 covers the retry).

## A cheap lead steering a weak worker

`LADDER=steer` asks whether a cheap model can lift a weak one by running the
search parts as tools (#389). The lead gets two tools, and both call the
worker. `propose` asks the worker for three next lines, and code marks each
line whose arithmetic is wrong. `finish` asks the worker to complete a
partial solution and give an answer. The lead may pass only lines the worker
proposed, and its answer counts only when a `finish` call returned it. So
the steer arm measures the worker's answers, picked by the lead.

The steps are arms rather than a climb: the worker alone with chain of
thought and with MCTS, the lead steering the worker, and the lead alone with
chain of thought and at high effort. The lead arms set `eval.RunScenario` as
their driver, since a step's driver carries on to the steps after it.

Haiku leading 1.7B on the MATH problems, each case three times, on
2026-12-02. Haiku costs $0.10 per million input tokens and $0.50 per
million output tokens, and 1.7B runs locally for nothing:

```
$ make exercise LADDER=steer LIVE=haiku FRONTIER=qwen3-1.7b REPEATS=3 PAR=4
step                      pass             change  usd/correct  sec/correct  tokens/correct
worker, chain of thought  29.7/50 (27-32)          -            45.23        1997
worker, MCTS              25.0/50 (24-26)  -4.7    -            243.05       32557
lead steers worker        23.7/50 (22-25)  ~-1.3   -            63.23        28070
lead, chain of thought    48.7/50 (48-49)  +25.0   $0.00053     4.58         1236
lead, high effort         48.7/50 (48-49)  ~+0.0   $0.00059     4.89         1342
```

The steer row shows no price because 1.7B's connection has none. Its Haiku
tokens cost $0.26 over 150 runs, or $0.0036 per correct answer. That's
about seven times what Haiku alone spends per correct answer, for half the
passes.

Steering lifted nothing the worker couldn't already do:

- **The lead acts as a judge.** 73 of the 150 steer runs ended on an answer
  a `finish` call returned, and 71 of those were right. In the other 77,
  Haiku wrote its own answer, which the arm doesn't count.
- **It refuses where the worker is weak.** The 77 runs fell on problems the
  worker solves 26% of the time on its own. The runs that passed fell on
  problems it solves 86% of the time. Haiku alone gets those 77 right 96%
  of the time, so it saw the worker's answers were wrong and fixed them.
- **Nothing hard comes back.** 1.7B never solves 9 of the problems, and the
  steer arm solved none of them.

High effort adds nothing over Haiku's chain of thought on this set. MCTS
scores below chain of thought on 1.7B here, as it did on GSM8K, at about 16
times the tokens.

So with Haiku already at 0.97 on MATH, steering 1.7B costs more and scores
less than asking Haiku. A fair test of steering needs a set where the cheap
lead fails on its own and still judges well.

## Escalating the unsure answers

`LADDER=cascade` asks whether sending only the worker's unsure answers to
the lead keeps most of the lead's score at a fraction of its cost (#21). Each
arm runs `think.Cascade` with the worker first and the lead second. The
worker answers every problem. A gate reads how sure the worker is, and the
lead runs only when the gate rejects the answer. The gates are:

- **A split vote.** The worker answers five times, and the lead runs when
  fewer than four answers agree.
- **The answer's logprobs** (#18). The lead runs when any token after the
  last "Answer:" has a logprob below -0.1.
- **The reply's mean logprob.** The lead runs when the mean over the whole
  reply falls below -0.08, or below -0.15.

Before choosing the gates, a probe sent the 50 problems to 1.7B three times
and asked for logprobs. AUROC rates a score by how often it ranks a right
answer above a wrong one, so 0.5 is a coin flip and 1 is perfect:

| score | AUROC |
|---|---|
| least likely token after "Answer:" | 0.58 |
| the reply's length (shorter is surer) | 0.76 |
| the reply's mean logprob | 0.80 |
| the reply's least likely token | 0.84 |

1.7B is about as sure of a wrong number as a right one, and its doubt shows
in the working. The reply's minimum ranks best, but most replies' minimums
fall between -2 and -4, since top-p sampling clips the tail. That leaves no
room for a threshold, so the gates use the mean.

Haiku as the lead and 1.7B as the worker, each case three times, on
2026-12-03. The second run (#467) added the length and judge arms and ran
1.7B alone again, so its journal holds 1.7B's logprobs. It took the other
arms from the first run's journal:

```
$ make exercise LADDER=cascade LIVE=haiku FRONTIER=qwen3-1.7b REPEATS=3 PAR=4 JOURNAL=…
step                                          pass             change  usd/correct  sec/correct  tokens/correct
worker, chain of thought                      29.0/50 (28-31)          -            39.91        1970
escalate a split vote                         45.3/50 (44-46)  +16.3   -            133.40       7711
escalate when answer min logprob < -0.1       39.3/50 (38-41)  -6.0    -            38.12        2348
escalate when reply mean logprob < -0.08      43.0/50 (41-45)  ~+3.7   -            36.43        2270
escalate when reply mean logprob < -0.15      38.0/50 (37-39)  -5.0    -            36.55        2190
escalate when the reply runs over 800 tokens  42.0/50 (41-43)  +4.0    -            33.30        2345
escalate when the lead judges it wrong        49.3/50 (49-50)  +7.3    -            32.97        4521
lead, chain of thought                        48.3/50 (47-49)  ~-1.0   $0.00051     4.30         1186
```

The cascade rows show no price because 1.7B's connection has none. The
journal splits each run's usage by model, and Haiku's share comes to:

| arm | sent to Haiku | Haiku's cost | per correct answer |
|---|---|---|---|
| split vote | 68 of 150 | $0.055 | $0.00040 |
| answer min < -0.1 | 73 of 150 | $0.044 | $0.00037 |
| reply mean < -0.08 | 66 of 150 | $0.053 | $0.00041 |
| reply mean < -0.15 | 35 of 150 | $0.034 | $0.00030 |
| reply over 800 tokens | 68 of 150 | $0.052 | $0.00041 |
| Haiku judges | all 150 checked, about 73 answered | $0.143 | $0.00097 |
| Haiku alone | 150 of 150 | $0.074 | $0.00051 |

The judge row counts an answer as sent when it differs from 1.7B's answer
on the same seed in the worker arm. That assumes llama-server repeats a
seeded reply exactly, so the count is approximate.

- **The answer's logprobs pick the wrong problems.** That gate sent more
  problems to Haiku than the -0.08 gate did, and scored 3.7 fewer.
- **The reply's mean picks better, and saves less than it looks.** At -0.08
  it sent 44% of the problems and spent 71% of Haiku's cost. The problems it
  sent are the hard ones, and Haiku writes about 1,540 tokens on each of
  them, against 940 on an average problem.
- **Reply length does almost as well, with no logprobs.** At 800 tokens it
  sent as many problems as the -0.08 gate, scored one fewer, and cost the
  same. It works on any worker, Anthropic's included.
- **The judge scores best and costs most.** It caught all but about one of
  1.7B's 63 wrong answers, and scored a point above Haiku alone. But Haiku
  checks each solution at about the length of solving it, so the arm cost
  almost twice what Haiku alone did.
- **The split vote scores well and runs slowest.** It drew five answers
  from the worker for every problem, so each correct answer took 133
  seconds against 36.

So on this set the best cheap gate saves about 30% of Haiku's cost and
gives up 5 of its 48 passes. The gate would save more with a lead whose
replies cost the same on easy and hard problems. A judge that is cheaper
than the lead, or told to check rather than re-solve, is the open question.

### Sweeping a threshold

`make sweep JOURNAL=<path>` replays the gates over a finished run's
journal. A gate keeps 1.7B's answer when its score clears the threshold,
and otherwise takes Haiku's answer from the lead's own arm, on the same
case and repeat. So a threshold can be tried without running anything. On
the second run's journal:

```
$ make sweep JOURNAL=…
score               AUROC
reply mean logprob  0.79
reply min logprob   0.83
reply length        0.73

escalate when                sent to lead  pass     lead cost
never                        0/150         29.0/50  -
reply mean logprob < -0.130  45/150        40.7/50  $0.0360
reply mean logprob < -0.089  60/150        43.0/50  $0.0431
reply mean logprob < -0.072  75/150        43.7/50  $0.0504
reply min logprob < -2.35    60/150        42.0/50  $0.0489
reply min logprob < -2.18    75/150        44.0/50  $0.0552
reply length > 839 tokens    60/150        40.3/50  $0.0485
reply length > 710 tokens    75/150        42.0/50  $0.0552
always                       150/150       48.3/50  $0.0737
```

(Rows trimmed to the middle shares.) The replay agrees with the live arms
to within their spread: the -0.08 arm scored 43.0 for $0.053, and the
replay at -0.089 scores 43.0 for $0.043. The replay sent 60 problems where
the arm sent 66. The arm ran on the first run's 1.7B replies, and the
replay on the second run's.

## Worked examples

A small model might do better after seeing a solved problem like the one
asked (#391). `LADDER=examples` tests that on GSM8K. Its `+ worked examples`
step embeds the question, finds the three nearest of 1,000 solved problems
from GSM8K's train split, and puts them in front of the problem through
`memory.NewRetrievalStage`. Each one comes with its worked solution and its
answer line. The eval comes from the test split, so the pool can't hold an
eval problem, and a test checks that. The ladder ends with the checked vote
over drafts that saw the examples.

`WORDPROB_EMBEDDER` picks the embedder. Unset, it is `chakratest.StubEmbedder`, a
bag of words, which CI uses. For a live run it is an http URL to an
OpenAI-compatible embeddings endpoint, set up below. On the problems we
looked at, Qwen3-Embedding found neighbours solved the same way. The sheep
problem (Toulouse has twice as many as Charleston, which has 4 times as many
as Seattle) drew a problem with the same chain of multiples about toads.

On 1.7B, each step three times on one 4-slot server, on 2026-12-02:

```
$ WORDPROB_EMBEDDER=http://127.0.0.1:8096/v1 make calibrate K=3 PAR=4 LADDER=examples STEP='<step>' LIVE=qwen3-1.7b
step                          pass@1  pass@3  always  sometimes  never  tokens/run  out/run
chain of thought              0.76    0.90    31      14         5      280         162
+ worked examples, first try  0.65    0.70    30      5          15     765         115
+ worked examples             0.72    0.80    31      9          10     882         186
```

The first try showed the examples and nothing else. It fixed 4 problems that
chain of thought missed at least twice in three, and broke 9 that chain of
thought solved at least twice. The wrong answers weren't copied from the
examples. Only 3 of the 53 matched an example's answer. Instead the model
copied the examples' style. GSM8K's solutions are terse, one line per step,
and the replies came out shorter, 115 tokens against chain of thought's 162.
They stopped writing out the facts before using them. On the sheep problem,
chain of thought worked from Seattle up to Toulouse and got 260. With the
examples, the model wrote "Toulouse has 2 * 20 = 40 sheep" and got 140. The
same reading came back in all three runs, and the "sometimes" problems fell
from 14 to 5. So the examples also made the model's answers more alike, and
there was less for sampling to recover. #451 saw the same with one example
in a prompt.

The step now also tells the model to use the examples for the setup only, and
to write out its own working in full, each given fact first. That lifts it to
0.72 and lengthens the replies again. It still breaks 3 problems and fixes 2,
and it still trails chain of thought at pass@1 and pass@3. The whole ladder
once, with that prompt:

```
$ WORDPROB_EMBEDDER=http://127.0.0.1:8096/v1 make exercise LADDER=examples LIVE=qwen3-1.7b PAR=4
step               pass   change  tokens/correct
chain of thought   37/50          395
+ worked examples  34/50  ~-3     1305
+ checked vote     37/50  ~+3     5951
```

The checked vote over drafts with examples gets 37. The main ladder's plain
vote gets 42. So worked examples don't help 1.7B on GSM8K, and they cost
three times the tokens per correct answer. The examples are long, and they
narrow the drafts the vote depends on. A pool written in the model's own
style, or examples picked by how a problem is solved rather than how it
reads, may do better. Neither is built yet.

## The eval

The first 50 problems of GSM8K's test set, in `testdata/gsm8k.jsonl` (MIT
licence, see `testdata/SOURCES.md`). The model ends with `Answer: <number>`.
The scorer reads the last number on the last such line, or the last number
in the answer when there's no such line, and passes it when it equals the
problem's answer.

The scripted model has one habit for each step to fix, so in CI the ladder
climbs 25, 40, 45 and 50. `scripted.go` lists the habits.

## Running local models

Each Qwen3 size runs on its own `llama-server`, with thinking off through the
chat template (`reasoningEffort: "none"` on a `llamacpp` connection sends
`enable_thinking: false`) and Qwen3's sampling for non-thinking use:

```
llama-server -m Qwen3-4B-Q4_K_M.gguf --port 8092 -c 32768 -np 4 --jinja \
  --temp 0.7 --top-p 0.8 --top-k 20 --min-p 0 -ngl 99
```

and a connection in the profile:

```json
"qwen3-4b": {"type": "llamacpp", "baseUrl": "http://127.0.0.1:8092/v1",
             "model": "qwen3-4b", "reasoningEffort": "none", "maxTokens": 4096}
```

The worked-examples step embeds with Qwen3-Embedding-0.6B on its own server.
It needs `--embedding` and Qwen3-Embedding's last-token pooling:

```
llama-server -m Qwen3-Embedding-0.6B-Q8_0.gguf --port 8096 --embedding \
  --pooling last -c 8192 -ub 2048 -b 2048 -np 4 -ngl 99
```

and `WORDPROB_EMBEDDER=http://127.0.0.1:8096/v1` on the run. The 8B server
already uses 8093.

## Running on a rented GPU

A Mac with 48 GB runs the 8B and 14B one at a time, and nothing bigger.
[iplane](https://github.com/panyam/iplane) rents a GPU, runs vLLM on it, and
puts its router in front (#438). The router reads only `model` from each
request, and passes the rest to vLLM unchanged, so the seed, the regex and
`enable_thinking` all arrive. vLLM batches concurrent requests, so `PAR` can
go well past 4.

Start iplane, with `RUNPOD_API_KEY` set, and deploy a size:

```
iplane serve
iplane deployment deploy qwen3-14b --provider runpod --class medium \
  --image vllm/vllm-openai:v0.27.1 --model Qwen/Qwen3-14B \
  --engine-args "--max-model-len 32768"
```

Then add a `vllm` connection to the profile. `baseUrl` is iplane's address,
and `model` is the deployment's model, which the router picks by:

```json
"qwen3-14b-gpu": {"type": "vllm", "baseUrl": "http://127.0.0.1:8080/v1",
                  "model": "Qwen/Qwen3-14B", "reasoningEffort": "none",
                  "maxTokens": 4096}
```

and calibrate through it:

```
make calibrate LIVE=qwen3-14b-gpu K=16 PAR=16 JOURNAL=.cal/14b-gpu.journal
```

`iplane deployment destroy qwen3-14b` stops the rental. The journal keeps
finished runs, so a run stopped partway resumes from it. A `vllm`
connection sends vLLM's `structured_outputs` for a grammar or regex, where a
`llamacpp` connection would send `grammar`, which vLLM ignores.
