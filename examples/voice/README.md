# The voice exercise

A customer calls a shop about a damaged bicycle. The voice agent finds the order and offers a
refund, and the customer cuts in halfway through the offer. This is mission #623's exercise. It
plays recorded customers into a voice session and checks what each call did to the order.

```
make voice-exercise            # both calls, on a scripted model
make voice-exercise TASK=53    # one call
```

| Check | Passes when |
|---|---|
| finished | the caller got to say every line |
| order state | the shop ended up as the task says, with no other change |
| agreed first | no change ran without the caller's agreement |
| interrupted | the session stopped the reply that the caller cut in on |
| cut message | the record keeps only what the caller heard. It prints NOT YET until #626 |

CI runs both calls on `chakratest.StubRealtime`, 50 times faster than people talk. A live model comes
with the OpenAI session (#625).

## Who decides what a yes is

`consent.go` is a policy on chakra's `PolicyGate`. Lookups always run. A change to an order runs only
when a judge says that the caller asked for it and agreed to it. "Sure" is as good as "yes". The
scripted run gives the judge's answers too.

The session holds a tool call until the caller's words are in, so the judge always has them. Task
53's script sends the words after the reply, as OpenAI's server sometimes does.

## Data

The two tasks, the policy and the shop's data come from
[τ²-bench](https://github.com/sierra-research/tau2-bench)'s retail domain (v2.0.0, MIT, see `testdata/LICENSE`). `shop.go`
has the tools these two tasks need.

An AI voice speaks the recordings. They are 8 kHz µ-law WAV files, as on a phone line, and
`go run . -record` makes any that are missing. It needs `OPENAI_API_KEY`. To change a line, edit it in
`testdata/tasks`, delete its clip and record again.
