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
| + sub-agents | each tool call | `search` gives way to `research`, a `FanOutSource` that sends one task to three sub-agents at once, one for each source. Each sub-agent asks for the lowest effort the provider sends, minimal on Gemini and low on Anthropic (#439) |
| + critic | turn end | a second call to the model reads the cited pages, and refuses an answer they don't support |
| + cost cap | each model call | a `TreeBudget` of 300,000 tokens per question, counted across the sub-agents too. In the calibration run on Haiku, the middle question took about 150,000 tokens and the costliest about 1,100,000, so the cap cuts off only the three longest |
| + step budget | each model call | from three steps before the cap of 12, each model call says how many steps are left, and asks the model to answer with what it has |

The sub-agents and the critic call the model outside the turn's own Runner,
so the turn's `Usage` leaves them out. The ladder counts them through a
meter on their provider, and each case's `eval.Setup.Spent` reports it. The
cost column includes them.

## What each step changed

This is an earlier run, from before the model rules in [../README.md](../README.md#which-models-the-tables-run-on) (#454). Flash-Lite costs more per correct answer than Haiku and passes fewer cases, so its tables aren't rerun.

Gemini 3.5 Flash-Lite at medium effort, each case three times, with `make
exercise LIVE=gemini-flash-lite REPEATS=3 PAR=4`, on 2026-12-01:

Four cases ran at once with `PAR=4`, against one shared state, so this table mixes cases and its numbers aren't reliable. Under #454 we don't rerun Flash-Lite, so this table stays as it is.

```
step              pass             change  usd/correct  sec/correct  tokens/correct  reasoning/correct
search + fetch    14.3/20 (14-15)          $0.0070      8.09         17367           555
+ citation check  14.7/20 (14-15)  ~+0.3   $0.0066      7.40         16222           526
+ plan slot       14.3/20 (14-15)  ~-0.3   $0.0101      10.42        23532           848
+ sub-agents      16.7/20 (16-18)  +2.3    $0.0874      25.41        230727          645
+ critic          16.3/20 (14-18)  ~-0.3   $0.1005      27.84        252445          1002
+ cost cap        16.7/20 (16-17)  ~+0.3   $0.0946      28.60        249481          1001
+ step budget     17.0/20 (17-17)  ~+0.3   $0.0918      28.66        242910          1046
```

The sub-agents add about two cases on every run. Before #439 they ran at
the connection's medium effort and sent 17,031 reasoning tokens per correct
answer. At minimal effort they send 645, and the row passes the same 16.7.
They still cost about 12 times the bare step per correct answer, because
three sub-agents read pages on each task. The plan slot added two cases in
the 2026-11-29 run and adds none in this one.

The critic, the cost cap and the step budget each still move the table by
less than the spread. The step budget passed 17 on all three runs, so it
narrows the spread, but its mean is within the rows above it.

Most of Flash-Lite's misses are turns that hit the 12-step cap. The case
lines say so ("agent: max steps exceeded"). The cap ended all 17 failed
turns on the bare step over the three runs. The sub-agents cut that to 5
of 10. The step budget aims at exactly these turns, and the cap still ended
all 9 of its failed turns. So Flash-Lite keeps searching after the note
tells it to answer.

Claude Haiku 5.5, each case three times, one case at a time, with pages
offloaded from `+ sub-agents` on, with `make exercise LIVE=haiku
REPEATS=3`, on 2026-12-03 (#464):

```
step              pass             change  usd/correct  sec/correct  tokens/correct
search + fetch    18.7/20 (18-19)          $0.0020      6.72         16292
+ citation check  18.3/20 (18-19)  ~-0.3   $0.0024      7.60         19949
+ plan slot       18.7/20 (18-19)  ~+0.3   $0.0029      10.78        22491
+ sub-agents      19.7/20 (19-20)  ~+1.0   $0.0116      19.40        90069
+ critic          18.3/20 (17-19)  ~-1.3   $0.0167      30.43        129988
+ cost cap        18.3/20 (18-19)  ~+0.0   $0.0151      28.39        116536
+ step budget     19.0/20 (18-20)  ~+0.7   $0.0128      24.34        99213
```

Haiku answers about 18.7 of 20 with search and fetch alone. No step moves
it by more than the spread. The sub-agents pass the most, and failed one
turn in three runs. They cost about 6 times the bare step per correct
answer. An earlier run had four cases sharing one state with `PAR=4`, and
put that at 14 times. The bare step's 4 failed turns all ran out of their
12 steps. The cost cap ended 4 of its 5 failed turns, and the step budget 1
of its 3, so on Haiku the cap still cuts off turns that might have
answered.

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

## The hard questions

Haiku passes 18 of 20 of the main questions on the bare step. So no step
can show what it adds there. The hard ladder (#455) runs the same seven
steps over 20 questions Haiku misses. They sit in `hardQuestions` in
`questions.go`, and `make exercise LADDER=hard` runs them.

We picked them by failure. Two drafts, 87 questions in all, went to Haiku's
bare step three times. The first draft had multi-hop chains, sums over
three pages, ages from two dates and archive conflicts, and Haiku passed
0.89 of it. The second draft aimed at facts that are hard to find, and
Haiku missed 29 of its 44 questions at least once. Three kinds of fact
trip it:

- **Buried.** "How high is the Hill of Sandwick, in metres?" The hill has
  no page. West Burra's page gives its height, 65 metres. A search for the
  hill ranks Yell first, because Yell's page mentions West Sandwick, and
  West Burra isn't in the top five.
- **Under another name.** "Which house served as headquarters for the
  Shetland Bus base in the town that Hanseatic merchants called
  Schaldewage?" Only Scalloway's page has the old name. It says the town
  held the Shetland Bus headquarters, but it doesn't name the house. The
  Shetland bus page names Dinapore House, and two other headquarters too.
- **Behind a search trap.** "In what year was the lighthouse on South Rona
  built?" A search ranks North Rona first. Its light dates from 1984. The
  answer is 1857, in David Stevenson's list of lighthouses.

When Haiku misses one, it mostly says it couldn't find the fact. It rarely
guesses. The set holds 14 questions it missed in some probe runs and 6 it
missed in every run. Two misses were the grader's fault, so we left them
out. One answer was right with a wrong citation, and one needed two names.
The table below comes from new runs, so the selection doesn't inflate it.

Claude Haiku 5.5, each case three times, one case at a time, with pages
offloaded from `+ sub-agents` on, with `make exercise LADDER=hard
LIVE=haiku REPEATS=3`, on 2026-12-03 (#464):

```
step              pass             change  usd/correct  sec/correct  tokens/correct
search + fetch    5.7/20 (5-7)             $0.0220      42.29        195604
+ citation check  6.3/20 (4-10)    ~+0.7   $0.0202      37.96        180057
+ plan slot       7.7/20 (7-9)     ~+1.3   $0.0211      50.50        178581
+ sub-agents      15.0/20 (13-16)  +7.3    $0.0289      43.60        229992
+ critic          16.3/20 (15-17)  ~+1.3   $0.0324      49.13        256718
+ cost cap        12.3/20 (11-13)  -4.0    $0.0357      58.11        281002
+ step budget     12.7/20 (12-14)  ~+0.3   $0.0337      55.94        265440
```

The bare step passes about 6 of 20, under the half we aimed for. The
12-step cap ended 29 of its 43 failed turns. Haiku keeps searching for the
buried fact and runs out of steps before it gives up.

The sub-agents add about 7 cases on every run. Three sub-agents search the
three sources at once, so a turn reads more pages within its 12 steps, and
a long page arrives as a stub rather than in chunks. They cost about 1.3
times the bare step per correct answer. The cap ended only 2 of their 15
failed turns. An earlier run had four cases sharing one state with `PAR=4`,
and showed the sub-agents at 8.7 of 20 for 4 times the bare step's cost.

The critic adds about one case more, within the spread, and passes the most
of any row. The cost cap's 300,000 tokens take 4 cases back. The
sub-agents' row spends about 230,000 tokens per correct answer, and a turn
that hunts longer goes over. The budget ended 17 of the cost cap's 23
failed turns, and 15 of the step budget's 22. So on hard questions the cap
still cuts off turns that were finding things.

On the stand-in model the hard ladder climbs 11, 14, 16, 20, 20, 20, 20.
`TestTheHardQuestionsClimb` checks it.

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
Since #439 the main ladder runs them at the lowest effort, and both tables
above come from that ladder. We kept this ladder as the record of why.

Claude Haiku 5.5, each case three times, one case at a time, with pages
offloaded from `+ sub-agents` on, with `make exercise LADDER=effort
LIVE=haiku REPEATS=3`, on 2026-12-03 (#464):

```
step               pass             change  usd/correct  sec/correct  tokens/correct
+ sub-agents       19.7/20 (19-20)          $0.0123      19.27        96489
sub-agents at low  19.7/20 (19-20)  ~+0.0   $0.0130      22.33        101469
```

Anthropic has no minimal, so Haiku's sub-agents get low. On Haiku low
effort changes nothing we can measure. Both rows pass the same cases, and
cost and time per correct answer sit within a few percent. An earlier run
had four cases sharing one state with `PAR=4`, and showed low effort saving
14%. That figure came from the mixed cases.

On the stand-in model both rows pass 16, and
`TestOnlyTheSubAgentsAskForMinimalEffort` checks which calls ask for which
effort.

## Do the agents need whole pages in view?

Every step resends the turn's history, and the history holds every page
fetched so far. So input is most of what research costs. `fetch` returns a
page 2,000 characters at a time, so a long page arrives in several results,
and each of them rides along on every later step.

#442 ran the main ladder through `+ sub-agents` twice. In the second row `fetch` returns the whole page, and each agent's
`fetch` goes through an `OffloadingSource`. A page of 4 KB or more becomes
its title, its URL and the first 400 characters, plus a ref. The model reads
the rest with `read_tool_result`, by a regular expression or a window. 42 of
the corpus's 82 pages are over 4 KB, and they hold 86% of its text. The row
changes two things at once, whole pages and offloading.

Each agent gets its own store, and each case starts with empty ones.

Claude Haiku 5.5, each case three times, one case at a time, with the
offload ladders #442 added, on 2026-12-03:

```
step               pass             change  usd/correct  sec/correct  tokens/correct
+ sub-agents       19.3/20 (19-20)          $0.0117      21.65        91613
+ offloaded pages  20.0/20 (20-20)  ~+0.7   $0.0115      20.60        89242
```

```
step               pass             change  usd/correct  sec/correct  tokens/correct
+ sub-agents       12.0/20 (11-13)          $0.0515      74.87        418832
+ offloaded pages  14.3/20 (14-15)  +2.3    $0.0258      43.02        203317
```

`ROWS=` splits the tokens. Per correct answer on the hard questions, input
fell from 394,763 tokens to 189,620. Uncached input fell from 149,529 to
69,057, and output from 24,068 to 13,696.

On the main questions offloading changes nothing. In 3 of them the answer
sits past the first 2,000 characters of its page, against 7 of the hard
questions. On the hard questions it halves the cost per correct answer, and
passes about 2 more cases. The two rows' ranges don't overlap. Each correct
answer also takes 43 seconds rather than 75. Most of the gain came on three
questions: the trawler rescue, the Erraid shore station and the Stevenson
low light. `+ sub-agents` failed them 7 times in 9 runs, mostly at the
12-step cap. The offload row failed them once.

The conflict questions compare a current page with an older revision. The
main set's two passed in every run of both rows, so a stub hid nothing
they needed. The hard set's one failed once in each row.
The journal keeps only the lead agent's turn, so this run can't say how
often the sub-agents used `read_tool_result`.

Since #464 the main, hard and effort ladders offload pages from `+ sub-agents`
on, and the offload ladders are gone. `TestRowsFromTheSubAgentsOnShowStubs`
checks which rows show stubs, and `TestAnOffloadedPageStaysCitableAndReadable`
checks that the citation check accepts a page read through a stub, including
the repeat stub a shared store gives.
