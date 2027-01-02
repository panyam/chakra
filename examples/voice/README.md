# The voice exercise

A customer calls a shop about a damaged bicycle. The voice agent finds the order and offers a
refund, and the customer cuts in halfway through the offer. This is one of 20 recorded calls in
mission #623's exercise. It plays each one into a voice session and checks what happened to the order.

```
make voice-exercise            # all 20 calls, on a scripted model
make voice-exercise TASK=53    # one call
make voice-exercise LIVE=gpt-realtime-2.1 RUNS=3    # a real model, 60 calls. Needs OPENAI_API_KEY
```

| Check | Passes when |
|---|---|
| finished | the caller got to say every line |
| found the order | the agent looked up every order that the caller asked about |
| order state | the shop ended up as the task says, with no other change. A failure lists what differs |
| agreed first | no change ran without the caller's agreement |
| interrupted | the session stopped the reply that the caller cut in on |
| cut message | the record keeps only the words that the caller heard of the reply they cut in on |

CI runs all 20 calls on `chakratest.StubRealtime`, 50 times faster than people talk. A scripted run
fails when a check does. A live run measures the model, so it prints a pass rate and fails only when a
call can't be held. It holds five calls at once and sends the recordings and the shop's sample data to
OpenAI. The price is about 15 cents a call on `gpt-realtime-2.1`.

## The baseline

Each task three times, on 2027-01-01, at commit 6218ed5d:

| | `gpt-realtime-2.1` | `gpt-realtime-2.1-mini`, one run each |
|---|---|---|
| Calls that passed | 58 of 60 | 11 of 20 |
| Failed, the agent misheard a name or number | 1 | 9 |
| Failed, the judge refused a correct change | 1 | 0 |
| A wrong change went through | 0 | 0 |
| Time to first audio, median | 1.45 s | 1.6 s |
| Time to first audio, 90% within | 1.8 s | 2.65 s |

The baseline leaves out "cut message", because no call passed it then. Since #626, the five tasks with a
cut-in pass it too. They passed 15 of 15 calls on `gpt-realtime-2.1`.

The full model wrote "Sophia" for a name that the caller spelled S-O-F-I-A. In the other failure, a
caller agreed to cancel two orders, and the judge wanted the order numbers confirmed again. The mini run
came before "found the order", and its clips still had longer pauses.

## Who decides what a yes is

`consent.go` is a policy on chakra's `PolicyGate`. Lookups always run. A change to an order runs only
when a judge says that the caller asked for it and agreed to it. "Sure" is as good as "yes". The
scripted run gives the judge's answers too. In a live run a small text model judges. It sees the
lookups' results, the call so far and the exact change.

When the caller cuts in, the agent's line ends in `[cut off]` after the last word they heard. So a
caller can't agree to a fee that the agent hadn't said yet.

The session holds a tool call until the caller's words are in, so the judge always has them. Task
53's script sends the words after the reply, as OpenAI's server sometimes does.

## What a recording can't do

A recorded caller can't answer a question. So each one says everything the agent needs, such as the
order number. Real people also pause, and a server that waits only half a second talks over them. The
exercise waits 900 ms (`endOfSpeech`), and that is part of every "time to first audio". `-record` cuts
pauses to half a second.

When the agent mishears a digit, a person would repeat it. The recording goes on to its next line, and
the call fails at "found the order".

## Data

The tasks, the policy and the shop's data come from
[τ²-bench](https://github.com/sierra-research/tau2-bench)'s retail domain (v2.0.0, MIT, see `testdata/LICENSE`). `shop.go`
ports its 16 tools. `TestShopMatchesTau2` compares them with what the Python ones did, and
`tau2_oracle.py` records that again after a change to the tasks or the data.

A new task needs its lines, the orders it is about and the changes it expects. CI makes up a script
for it unless it has its own.

An AI voice speaks the recordings. They are 8 kHz µ-law WAV files, as on a phone line, and
`go run . -record` makes any that are missing. It needs `OPENAI_API_KEY`. To change a line, edit it in
`testdata/tasks`, delete its clip and record again. Then listen to the clip or transcribe it. The
text-to-speech model left out the last sentence of several long lines, or said a digit twice.
