# research

An agent that researches a question across sources and answers with
citations (#355). Research is the second most common use case in LangChain's
2026 survey of agent builders. This one answers questions about Shetland's islands and
lighthouses from snapshots of real pages, so every run sees the same pages and
CI needs no network.

## The sources

`testdata/pages` holds 81 pages as plain text, from three sources:

| source | pages | what it holds |
|---|---|---|
| wikipedia | 64 | current Wikipedia pages on Shetland's islands and lighthouses, the Stevenson engineers and the Fair Isle ferry, and on other Scottish islands and lighthouses that a search turns up beside them |
| wikivoyage | 10 | current Wikivoyage pages: ferries, flights and fares |
| archive | 7 | Wikipedia pages as they stood at the end of 2015, before the 2022 census |

Each file has a header with its URL, title, source and revision, and then the
page's text, cut before its references. `testdata/SOURCES.md` links every
revision, and the text is under CC BY-SA 4.0. An archive page's URL is the
real `index.php?oldid=` link for that revision.

Two tools read them, and both run in the same process:

| tool | does |
|---|---|
| `search(query, source?)` | the five best pages for the query's words, each a title, a URL and a source |
| `fetch(url, offset?)` | 2,000 characters of the page from `offset`, and where the next part starts. Any URL outside the snapshots gets an error |

`search` weights each word by how rare it is across the pages. It is a
small stand-in for a web search engine. The first calibration runs had
`search` return the sentence that matched best, and `fetch` the whole page.
Haiku 5.5 then passed 19 of 20 with the bare step, so no step could show it
helping. Search without snippets, pages in parts, and the pages that look
relevant but aren't make a model read before it answers.

## The eval

Twenty questions in `questions.go`, in the style of GAIA. Each has a short
answer, and two scorers grade it:

- **Answer** passes when the answer names one of the accepted forms as whole
  words, with its URLs taken out. For a question that names two choices, such
  as "Sumburgh Head or Muckle Flugga", the right one has to come first.
- **Cites** passes when every URL the answer cites is a page in the snapshots,
  and at least one of them supports the answer.

These trip a model:

- **A page in between.** "The engineer who built the Sule Skerry lighthouse
  had an uncle who designed a shelter for meteorological instruments. What
  is that shelter called?" The Sule Skerry page doesn't name the engineer.
  David Alan Stevenson's page lists Sule Skerry among his lighthouses, and
  names his uncle Thomas. Thomas Stevenson's page names the Stevenson screen.
- **Sums across pages.** "How old was David Stevenson on the day Muckle
  Flugga Lighthouse was first lit?" He was born on 11 January 1815, and the
  light was first lit on 1 January 1858. That's 42, not 43.
- **An older revision.** "What was the population of Foula at the most recent
  census?" The 2015 revision says 38 people. The current page says 17 at the
  2022 census.

## The steps

| step | hook | adds |
|---|---|---|
| search + fetch | tools | the two tools, and a prompt asking for a short answer and its URLs |
| + citation check | turn end | refuses an answer that cites nothing, or cites a URL the turn never fetched |
| + plan slot | each model call | a `plan` slot the model writes with `write_slot`: the sub-questions, and each fact with its URL. The slot goes before every model call |
| + sub-agents | each tool call | `search` gives way to `research`, a `FanOutSource` that sends one task to three sub-agents at once, one for each source |
| + critic | turn end | a second call to the model reads the cited pages, and refuses an answer they don't support |
| + cost cap | each model call | a `TreeBudget` of 300,000 tokens per question, counted across the sub-agents too. In the calibration run on Haiku, the middle question took about 150,000 tokens and the costliest about 1,100,000, so the cap cuts off only the three longest |
| + step budget | each model call | from three steps before the cap of 12, each model call says how many steps are left, and asks the model to answer with what it has |

The sub-agents and the critic call the model outside the turn's own Runner,
so the turn's `Usage` leaves them out. The ladder counts them through a
meter on their provider, and each case's `eval.Setup.Spent` reports it. The
cost column includes them.

## What each step changed

Gemini 3.5 Flash-Lite, each case three times, with `make exercise
LIVE=gemini-flash-lite REPEATS=3`, on 2026-11-29. The connection has no
price, so the cost column is empty:

```
step              pass             change  usd/correct  sec/correct  reasoning/correct
search + fetch    13.7/20 (13-14)          -            9.19         674
+ citation check  12.7/20 (12-13)  ~-1.0   -            9.84         668
+ plan slot       14.7/20 (14-15)  +2.0    -            9.57         486
+ sub-agents      16.7/20 (16-17)  +2.0    -            34.82        17031
+ critic          16.7/20 (15-18)  ~+0.0   -            35.59        19460
+ cost cap        15.7/20 (15-16)  ~-1.0   -            38.52        19309
+ step budget     16.0/20 (15-17)  ~+0.3   -            39.60        19213
```

The plan slot and the sub-agents each add two cases on every run. The
sub-agents also send 25 times the reasoning tokens per correct answer,
since three sub-agents think on each task. So most of what a Flash-Lite run
costs is in the last four rows. The critic, the cost cap and the step
budget each move the table by less than the spread.

Most of Flash-Lite's misses are turns that hit the 12-step cap. The case
lines say so ("agent: max steps exceeded"), and the cap ended 18 of the 19
failed turns on the bare step over the three runs. The sub-agents cut that
to 9. The step budget aims at exactly these turns, and it ended 10 of its
12. So Flash-Lite keeps searching after the note tells it to answer.

Claude Haiku 5.5, each case once, with `make exercise LIVE=haiku`:

```
step              pass   change  usd/correct  sec/correct
search + fetch    18/20          $0.0023      8.07
+ citation check  18/20  ~+0     $0.0024      9.18
+ plan slot       17/20  ~-1     $0.0037      14.27
+ sub-agents      19/20  ~+2     $0.0145      26.59
+ critic          19/20  ~+0     $0.0219      39.57
+ cost cap        17/20  ~-2     $0.0225      44.05
```

Haiku answers 18 of 20 with search and fetch alone. No step moves it by
more than two cases, and one run can't tell a change that small from noise.
Each step costs more: the sub-agents cost six times as much per correct
answer as the bare step, and the critic half as much again. Most of
Haiku's misses on the two hardest questions are turns that ran out of their
12 steps while paging through pages. The cost cap ended two turns that
would have answered.

[WALK.md](WALK.md) is one recorded walk on Haiku, with every case's line
and what each step adds. It runs all seven steps and passed 18, 18, 19, 19,
17, 20, 18, so on Haiku the step budget moves the table by less than one run
can measure. The walk cost $1.49. It re-renders from `walk-haiku.json` with
no model calls: `make walk-md LIVE=haiku` in this directory.

On the stand-in model the ladder climbs 4, 8, 13, 16, 20, 20, 20, one
habit fixed by each step up to the cost cap. The step budget has no habit
of its own to fix, and `TestTheStepBudgetStepAddsTheNote` checks it adds
the note. `TestEachStepFixesAHabit` checks it, and `scripted.go`
lists the habits.

## Do the sub-agents need to think?

Each sub-agent gets a narrow task, such as finding one fact in one source.
But on Flash-Lite at medium effort, they sent 25 times the reasoning tokens
per correct answer. The effort ladder (#424) asks whether that thinking
helps. It runs the ladder through `+ sub-agents` twice. The first row keeps
the connection's effort everywhere. The second asks the sub-agents for the
lowest effort the provider sends, which is minimal on Gemini and low on
Anthropic. The lead agent stays at the connection's effort. A request stage
on each sub-agent's Runner sets the effort, as codeq's effort ladder does
for the whole agent.

Gemini 3.5 Flash-Lite at medium effort, each case three times, with `make
exercise LADDER=effort LIVE=gemini-flash-lite REPEATS=3`, on 2026-11-30:

```
step                   pass             change  usd/correct  sec/correct  reasoning/correct
+ sub-agents           16.3/20 (16-17)          $0.1562      38.36        15563
sub-agents at minimal  17.3/20 (16-18)  ~+1.0   $0.0937      27.95        353
```

At minimal effort the sub-agents pass about as many cases, within the
spread. Reasoning tokens per correct answer drop from about 15,600 to about
350, so nearly all of the first row's thinking came from the sub-agents.
Each correct answer costs 40% less and takes 27% less time. Fewer turns ran
out of steps too. All 11 of the first row's failed turns hit the 12-step
cap, against 4 of the second row's 8.

So on this eval, the sub-agents' narrow tasks don't need native thinking.
The main ladder still runs them at the connection's effort. Moving it to
minimal would change every later row, so it needs a full rerun of both
tables.

On the stand-in model both rows pass 16, and
`TestOnlyTheSubAgentsAskForMinimalEffort` checks which calls ask for which
effort.
