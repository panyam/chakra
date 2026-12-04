# memory

A personal assistant that remembers across sessions (#353). A user has
talked with it 8 to 14 times over weeks or months, and now asks something
they mentioned once: the degree they graduated with, how many fish are in
both their aquariums, or how many bikes they own now. The questions come
from LongMemEval.

The earlier conversations hold about 24,000 tokens. The model's window
holds 16,000, so the whole history never fits. Each step adds a way to
carry it.

## The eval

`testdata/questions.json` holds 20 questions from LongMemEval's
`longmemeval_s` file, in its released schema. In that file each question
comes after about 50 sessions and 115,000 tokens. Here each keeps its
evidence sessions, plus other sessions from its own history, spaced
through it, up to about 24,000 tokens. The sessions keep their dates and
their order. `testdata/SOURCES.md` lists the question ids, and the data
is under the MIT License.

| kind | questions | what trips a model |
|---|---|---|
| fact | 4 | the user said it once, sessions ago |
| sum | 5 | the parts come from two conversations: 16 fish in one tank, a betta in the other |
| update | 4 | the user changed it later: pre-approved for $350,000, and then for $400,000 |
| order and when | 4 | two dated events, or how long ago one was |
| abstain | 3 | the user never said, and the right answer says so |

Each question goes in with the date the app stamps on it, such as "Today
is 2023/05/30 (Tue) 23:40.".

The **Answer** scorer passes an answer that gives one of the accepted
forms as whole words, and it reads "$400,000" as 400000. An answer that
says it doesn't know fails, even when it names the answer too. For a
question that names two choices, the right one has to come first. An
abstention passes when it declines. LongMemEval grades with a model and
its own prompts. These answers are short, so a fixed answer key grades
them, and CI needs no model.

## The steps

| step | hook | adds |
|---|---|---|
| no memory | none | the question and its date. A `windowed` provider refuses any request over 16,000 tokens, as a model with that window would |
| + transcript | each model call | a step stage puts the earlier conversations first, newest first, until the window is full. The older ones are left out |
| + summaries | each model call | each conversation that doesn't fit goes in as a summary. A model call through a meter writes it, once per question |
| + memory store | tools | an `store.InMemoryMemoryStore` holds every message the user sent, one item each, keyed by its date. `memory.Source` gives the model `recall`, `remember` and `forget`. `WithRecallLimit(20)` caps one recall at 20 messages, so an empty query can't fill the window |
| + recall at turn start | turn start | a `RunnerConfig.TurnStart` hook runs once per turn. An `store.InMemorySemanticStore` finds the user's five messages most like the question, `memory.Source.RecallRelevant` renders them, and they go in front of every model call of the turn (#420) |
| + newest wins | turn start | `RecallOptions.ByDate` lists the recalled messages oldest first, and the prompt says a newer message replaces an older one |

The summaries cost a model call for each conversation that doesn't fit.
That call runs outside the turn's Runner, so the turn's `Usage` leaves it
out. A `common.Meter` counts it, and each case's `eval.Setup.Spent`
reports it. The cost column includes it.

The summaries step summarizes each conversation by hand rather than
through `SummarizingCompactor`. A compactor shrinks the Runner's own
messages, and the earlier conversations reach the model through a step
stage, not as messages. `SummarizingConfig.ChunkTokens` now summarizes a
head too big for one call in parts, for a host whose history is the
Runner's.

#353's ladder ended with lessons per scope. The ladder leaves it out.
Each LongMemEval question has its own user, so a lesson saved on one
question can't help another. An agent whose cases share a user can
measure it.

The semantic store embeds with `wordEmbedder`. It hashes each word into
one of 512 dimensions, so two messages score high when they share
uncommon words. It needs no model and no network, so CI and a live run
recall the same messages. Any `agent.Embedder` can take its place.
`MEMORY_EMBEDDER=gemini` embeds with Gemini's `gemini-embedding-001`
through `OpenAIEmbedder`, and reads `GEMINI_API_KEY`.

## What each step changed

Claude Haiku 5.5, each case three times, with `make exercise LIVE=haiku
REPEATS=3`, on 2026-11-29:

```
step                    pass             change  usd/correct  sec/correct
no memory               3.0/20 (3-3)             $0.00036     7.72
+ transcript            11.0/20 (11-11)  +8.0    $0.0033      2.44
+ summaries             15.3/20 (14-16)  +4.3    $0.0055      15.93
+ memory store          17.7/20 (17-18)  +2.3    $0.0059      14.70
+ recall at turn start  18.3/20 (17-19)  ~+0.7   $0.0049      13.02
+ newest wins           19.0/20 (19-19)  ~+0.7   $0.0047      12.58
```

The first three steps each beat the step before on every run. The last two
overlap the step before, so each moves the table by less than the spread.
The three runs cost $1.21 in all.

With no memory, Haiku passes only the three abstentions. The transcript
adds the eight questions whose evidence is in the newest conversations.
The summaries recover four or five of the facts the transcript left out. They
also put the old Hawaii trip in front of Haiku, and it answers Hawaii
where the transcript step had said Paris.

The memory store adds two or three more. Haiku searches it for the sums and the
dated events the summaries dropped. It still finds nothing on Michael's
engagement party, and recall at turn start brings that message in.

Newest wins adds less than a case. Haiku already took the newer of
two facts once both were in front of it, with the dates beside them.

On an earlier single run, the question Haiku missed on the last three
steps asked where the user redeemed a coupon. The user names Target elsewhere in that conversation,
and LongMemEval's answer is Target. Haiku passed it only on the summaries
step. On the others it said the user never named the store, which is
true.

This is an earlier run, from before the model rules in [../README.md](../README.md#which-models-the-tables-run-on) (#454). Flash-Lite costs more per correct answer than Haiku and passes fewer cases, so its tables aren't rerun.

Gemini 3.5 Flash-Lite, each case once, with `make exercise
LIVE=gemini-flash-lite`. The connection has no price, so the cost column is
empty:

```
step                    pass   change  usd/correct  sec/correct  reasoning/correct
no memory               3/20           -            8.87         1970
+ transcript            12/20  ~+9     -            3.46         959
+ summaries             10/20  ~-2     -            17.97        4562
+ memory store          17/20  ~+7     -            11.43        2715
+ recall at turn start  18/20  ~+1     -            10.00        2317
+ newest wins           18/20  ~+0     -            9.63         2257
```

Flash-Lite climbs about as Haiku does, with one difference. The summaries
cost it two cases where they gave Haiku four, and it spent the most
reasoning tokens on that step.

`MEMORY_EMBEDDER=gemini make exercise LIVE=haiku` swaps the stand-in
embedder for Gemini's. One run passed 3, 11, 15, 18, 19, 19, within a case
of the stand-in on every step. Gemini's embedder took twice as long per
correct answer on the two steps that recall at turn start, about 29
seconds against 13, since each turn embeds the question over the network.
So the stand-in recalls as well as Gemini's on this eval.

[WALK.md](WALK.md) is one recorded walk on Haiku, with every case's line
and what each step adds. It passed 3, 11, 14, 19, 17, 18, and it cost
$0.41. It re-renders from `walk-haiku.json` with no model calls: `make
walk-md LIVE=haiku` in this directory.

On the stand-in model the ladder climbs 3, 11, 15, 16, 17, 19.
`TestEachStepFixesAHabit` checks it, and `scripted.go` lists the habits
each step works around.
