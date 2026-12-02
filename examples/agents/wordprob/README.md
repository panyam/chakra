# wordprob

50 grade-school word problems from GSM8K, each with one numeric answer that
code checks exactly. It's the first task of the thinking mission (#395). Its
ladder starts from the bare model and adds one primitive per step: chain of
thought, then a vote, then a calculator tool under the vote. Other ladders
try a primitive against chain of thought on its own, such as least-to-most
below.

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
answer, and the same scorer checks it. Solutions run longer here, so the
connections cap replies at 2048 tokens rather than 1024. The same setup, on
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

Some of those misses are the token cap rather than the model. A rerun on 1.7B
on 2026-12-01 counted the replies that hit `maxTokens`:

```
$ make calibrate K=16 PAR=4 LADDER=math STEP='+ chain of thought' LIVE=qwen3-1.7b
model       cases  pass@1  pass@4  pass@16  always  sometimes  never  cut
qwen3-1.7b  50     0.56    0.73    0.90     15      30         5      125
```

125 of the 800 replies stopped at 2048 tokens. Of the five problems it never
solved, one was cut off in 15 of its 16 runs and another in 12, so those two
may be the cap and not the model. The other 88 cut-off replies fell on
problems it solves some of the time. A higher cap would likely raise pass@1
here, and the table above is a floor.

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

## Search against the vote

The last two steps run `agent.Search` (#388). The model writes the solution
one line at a time, proposing three next lines from each partial solution.
Code checks every equation in a line with calc's evaluator and throws out a
line whose arithmetic is wrong. The model then judges each line yes or no,
and a partial solution scores the share of its lines judged right. Beam
search keeps the best two partial solutions at each level. Best-first
always extends the best one at any depth. Lines that computed the same
numbers in the same order merge. A problem gets at most 30 judged lines,
and a search with no answer by then finishes its best partial solution in
one more call.

On 1.7B, the vote and both searches three times each, on one 4-slot server,
on 2026-12-01:

```
$ make calibrate K=3 PAR=4 STEP='<step>' LIVE=qwen3-1.7b
step           pass@1  pass@3  always  sometimes  never  tokens/run  out/run  sec/run
+ vote         0.81    0.86    37      6          7      1404        817      9.0
+ beam search  0.59    0.80    16      24         10     11144       1215     17.5
+ best-first   0.58    0.74    20      17         13     11783       1307     17.8
```

Search does worse than the vote and costs about eight times the tokens.
Beam search does at least two runs worse than the vote on 10 problems and
better on one. Best-first does worse on 14 and better on one. Both score
below chain of thought alone, which passed 0.78 in the ladder above and
0.80 in the calibration, so the search loses ground rather than failing to
add any. We didn't replay the
losses to count their causes. The failures we read, and how the search is
built, point at three.

- **One line at a time breaks up the working.** On the robe problem (2
  bolts of blue, half that much white), the search set up a variable x for
  the blue fiber, dropped the given 2, and answered 1.5. Chain of thought
  gets it right. A model that writes one line per call can't plan the
  lines after it.
- **The judge is the same 1.7B, and it misses setup errors.** On the James
  problem (3 sprints, 3 times a week, 60 meters each), it judged
  "3 sprints × 60 meters = 180 meters" right. The arithmetic is right too,
  so the code check passed it, and the search answered 180 instead of 540.
  #445 found setup errors are most of 1.7B's misses, and only the judge can
  catch them.
- **The search throws away agreement.** The vote keeps the answer most
  drafts reach, and at 80% right per draft the majority is usually right. A
  merge in the search drops the second branch that reached the same
  working, instead of counting it in that working's favor.

The tokens go mostly to the judge. Each judgement resends the problem and
every line so far, and a problem can take 30 of them.

So a search over 1.7B's own lines, judged by 1.7B, doesn't help on GSM8K.
The checkable part, arithmetic, is not where 1.7B goes wrong. Two changes
keep what the vote does well: search over whole chain-of-thought solutions
rather than lines, and count merged branches as votes for their answer.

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
             "model": "qwen3-4b", "reasoningEffort": "none", "maxTokens": 2048}
```
