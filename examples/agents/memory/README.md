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
| + summaries | each model call | each conversation that doesn't fit goes in as a summary. `SummarizingCompactor.Summarize` writes it through a meter, once per question, a chunk at a time when a conversation is bigger than the window. Its `Render` keeps the dated text the prompt was tuned on |
| + memory store | tools | an `InMemoryMemoryStore` holds every message the user sent, one item each, keyed by its date. `MemorySource` gives the model `recall`, `remember` and `forget` |
| + recall at turn start | turn start | a `RunnerConfig.TurnStart` hook runs once per turn. An `InMemorySemanticStore` finds the user's five messages most like the question, and `MemorySource.RecallRelevant` puts them in front of every model call of the turn |
| + newest wins | turn start | `RecallOptions.ByDate` lists the recalled messages in date order, and the prompt says a newer message replaces an older one |
| + lessons per user | turn start | the first time a user asks, a model call per earlier conversation writes lessons about them, one per topic, into a store under the user's namespace. A newer lesson on a topic replaces the older one. A second `TurnStart` hook shows them |

The summaries cost a model call for each conversation that doesn't fit.
That call runs outside the turn's Runner, so the turn's `Usage` leaves it
out. A `common.Meter` counts it, and each case's `eval.Setup.Spent`
reports it. The cost column includes it.

The semantic store embeds with `wordEmbedder`. It hashes each word into
one of 512 dimensions, so two messages score high when they share
uncommon words. It needs no model and no network, so CI and a live run
recall the same messages. Any `agent.Embedder` can take its place.
`MEMORY_EMBEDDER=gemini` embeds with Gemini's `gemini-embedding-001`
through `OpenAIEmbedder`, and reads `GEMINI_API_KEY`.

## What each step changed

Claude Haiku 5.5, each case three times, on main before the lessons step
and the move to `TurnStart` (#408), with `make exercise LIVE=haiku
REPEATS=3`:

```
step                    pass             change  usd/correct  sec/correct
no memory               3.0/20 (3-3)             $0.00035     7.24
+ transcript            11.3/20 (11-12)  +8.3    $0.0032      2.21
+ summaries             15.3/20 (15-16)  +4.0    $0.0055      15.02
+ memory store          18.0/20 (17-19)  +2.7    $0.0054      13.32
+ recall at turn start  18.3/20 (17-19)  ~+0.3   $0.0049      12.80
+ newest wins           19.0/20 (19-19)  ~+0.7   $0.0046      12.09
```

The same three runs after #408 are pending. A first run with the
compactor's own wording for the summaries lost two to three questions on
every step from summaries on, so the summaries now pass memory's dated
text through `SummarizingConfig.Render`.

An earlier run, each case once, with `make exercise LIVE=haiku`:

```
step                    pass   change  usd/correct  sec/correct
no memory               3/20           $0.00036     7.49
+ transcript            11/20  ~+8     $0.0033      2.64
+ summaries             15/20  ~+4     $0.0056      15.18
+ memory store          18/20  ~+3     $0.0052      13.53
+ recall at turn start  19/20  ~+1     $0.0048      12.54
+ newest wins           19/20  ~+0     $0.0047      12.68
```

With no memory, Haiku passes only the three abstentions. The transcript
adds the eight questions whose evidence is in the newest conversations.
The summaries recover five of the facts the transcript left out. They
also put the old Hawaii trip in front of Haiku, and it answers Hawaii
where the transcript step had said Paris.

The memory store adds three more. Haiku searches it for the sums and the
dated events the summaries dropped. It still finds nothing on Michael's
engagement party, and recall at turn start brings that message in.

Newest wins changes nothing on this run. Haiku already took the newer of
two facts once both were in front of it, with the dates beside them.

The question Haiku misses on the last three steps asks where the user
redeemed a coupon. The user names Target elsewhere in that conversation,
and LongMemEval's answer is Target. Haiku passes it only on the summaries
step. On the others it says the user never named the store, which is
true. One run can't tell a change of a case or two from noise.

After this run, one question's history changed: the racket question lost
a session that held a GitHub token, and other sessions took its place.
That question alone, rerun on every step, failed and passed on the same
steps as before.

On the stand-in model the ladder climbs 3, 11, 15, 16, 17, 19, 20.
`TestEachStepFixesAHabit` checks it, and `scripted.go` lists the habits
each step works around.
