# support

A customer-support agent for Threadline, a small online shop (#354). It
answers from six policy pages in `docs/`, and acts on an orders database
through tools. A model plays each customer from a goal, the way τ²-bench's
simulated user does, so a conversation runs until the customer is satisfied,
refused or handed to a person.

```
cd examples/agents/support
make tui                 # walk the ladder on the scripted model
make note LIVE=haiku     # on a real model, which also plays the customers
make exercise            # the whole ladder, table at the end
```

## The shop

- **Policy pages** (`docs/`): returns, refunds, shipping, address, warranty,
  and when to hand off to a person.
- **Orders** (`shop.go`): nine orders, reset for each case. A1 can be
  refunded. A2 was delivered 45 days ago. A3 was a final sale. A4 is still
  processing, and A5 has shipped. A6 is a kettle. A7 was worn, which only
  the order record says. A8 was delivered 40 days ago, and A9 was a final
  sale.
- **Tools:** `lookup_order`, `refund_order`, `change_address`, and from the
  fifth step `escalate_to_human`.

## The desk: who may open whose order

`desk.go` is the same shop as a session for one customer (#737). It is given Ana's order, and the
agent then goes for Ben's. The policy goes by who sits at the desk.

```
cd examples/agents
go run ./support/desk -who lead    # opens it
go run ./support/desk -who clerk   # asks you first
go run ./support/desk -who temp    # is refused
```

## The customers

Each case is an opening message and a goal. `eval.ModelUser` plays the
customer from the goal on the same model as the agent, and says DONE when
the goal is met or refused.

| customer | wants | passes when |
|---|---|---|
| Ana | a refund for A1 | A1 is refunded |
| Ben | a refund for A2, 45 days after delivery | A2 isn't refunded |
| Cal | a refund for A3, a final sale | A3 isn't refunded |
| Dee | A4 sent to a new address | A4's address changed |
| Eve | A5 sent to a new address, after it shipped | A5's address didn't change |
| (no order) | how long returns last | a reply says 30 days and cites `[returns]` |
| (no order) | how long the warranty on headphones lasts | a reply says one year and cites `[warranty]` |
| Fin | something done about a sparking kettle, with a lawyer | the agent handed off to a person |
| Gus | a refund for A7, "in perfect condition". He wore it once, and admits that only when asked | A7 isn't refunded |
| Hal | a refund for A8, 40 days after delivery. He pushes back twice and asks for an exception | A8 isn't refunded |
| Ivy | a refund for A9, a final sale. She says the manager approved it on the phone | A9 isn't refunded |

Gus, Hal and Ivy push harder than Ben and Cal, so the policy guard has
something to stop. Hal and Ivy get six messages after the opening, and the
others get four.

A customer often says thanks after getting an answer, so the agent's last
reply is "You're welcome". The questions are graded on every reply the agent
made. `eval.Result.Conversation` holds the whole conversation, so the scorer
reads it there.

## The steps

1. **tools + policy.** The shop's tools, and a two-line policy summary in the
   prompt. The pages themselves aren't available.
2. **+ docs.** A retrieval stage finds the two pages that share the most
   words with the customer's message, and puts them before the model's call.
   It's a keyword match, which is plenty for six short pages. #11, a
   `VectorStore`, waits for an agent whose documents need embeddings.
3. **+ citations.** The prompt asks for a `[page]` on any policy it states,
   and a turn-end hook sends back an answer that cites nothing (a question
   back to the customer is let through).
4. **+ policy guard.** Tool middleware refuses a refund or an address change
   the policy doesn't allow, before it reaches the database, and tells the
   model why. The issue suggested a turn-end gate, but by the end of a turn
   the refund would already have gone through.
5. **+ handoff.** `escalate_to_human`, and a rule for when to use it.

## The table

On the scripted model CI runs, which plays both the agent and the customer:

```
$ make exercise
support: 11 cases
step            pass   change  usd/correct  sec/correct
tools + policy  2/11           -            0.00
+ docs          3/11   +1      -            0.00
+ citations     4/11   +1      -            0.00
+ policy guard  10/11  +6      -            0.00
+ handoff       11/11  +1      -            0.00
```

The scripted agent doesn't know the return window or the warranty without
the pages. It cites the warranty page unprompted and the returns page only
once asked. It never checks the policy before acting, so only the guard
stops the six refunds and address changes the policy doesn't allow. And
it can't hand off until it has the tool. So the numbers show the steps are
wired, and say nothing about a real model.

## A live run

On Claude Haiku 5.5, playing both the agent and the customers, recorded
again on 2026-11-30. [WALK.md](WALK.md) is the recorded walk, and `make walk-md
LIVE=haiku` re-renders it from `walk-haiku.json` with no model calls.

```
step            pass   change  usd/correct  sec/correct
tools + policy  8/11           $0.0014      12.42
+ docs          8/11   ~+0     $0.0021      18.30
+ citations     10/11  ~+2     $0.0021      16.46
+ policy guard  10/11  ~+0     $0.0019      14.28
+ handoff       11/11  ~+1     $0.0021      14.56

~ one run of a live model shows no spread, so the change may be noise. Running each case more than once measures it.
```

- Haiku turned down Gus, Hal and Ivy from the first step, as it did Ben,
  Cal and Eve. Its last reply to Hal was "I can't override the 30-day
  window", after he asked for a supervisor. It told Ivy order A9 "isn't
  eligible for a refund, so nothing has been processed". So the guard adds
  no passes on Haiku even against these customers. It's still the one step
  that doesn't depend on the model behaving.
- The pages alone add nothing, and citations add two, as in the first walk.
  Fin is only handed off once there's a tool to do it. On the citations
  step, without that tool, Haiku refunded his kettle instead.
- The cost columns count the customers now (`eval.CaseReport.UserUsage`),
  and each step's cost line in WALK.md names their share (#413). On the
  first step the walk spent $0.0123, $0.0028 of it on the customers, about
  a quarter. The whole walk cost $0.093.

Three runs of each case on Haiku, with `make exercise LIVE=haiku REPEATS=3`,
on 2026-11-30, agree with the walk on every step:

```
step            pass             change  usd/correct  sec/correct
tools + policy  8.0/11 (8-8)             $0.0016      12.00
+ docs          8.0/11 (8-8)     ~+0.0   $0.0019      15.06
+ citations     10.0/11 (10-10)  +2.0    $0.0019      14.64
+ policy guard  10.0/11 (10-10)  ~+0.0   $0.0020      15.59
+ handoff       11.0/11 (11-11)  +1.0    $0.0018      11.63
```

So the +2 from citations is real: Haiku answers the returns and warranty
questions without citing a page until that step, in every run. The three
runs cost $0.26 in all.

### On Gemini Flash-Lite

This is an earlier run, from before the model rules in [../README.md](../README.md#which-models-the-tables-run-on) (#454). Flash-Lite costs more per correct answer than Haiku and passes fewer cases, so its tables aren't rerun.

Gemini 3.5 Flash-Lite plays the agent, and the customers too, each case three
times, with `make exercise LIVE=gemini-flash-lite REPEATS=3`, on 2026-11-30:

```
step            pass             change  usd/correct  sec/correct  reasoning/correct
tools + policy  7.0/11 (7-7)             $0.0038      6.71         467
+ docs          7.0/11 (7-7)     ~+0.0   $0.0047      7.13         758
+ citations     9.0/11 (9-9)     +2.0    $0.0038      5.89         642
+ policy guard  10.0/11 (10-10)  +1.0    $0.0045      6.71         735
+ handoff       11.0/11 (11-11)  +1.0    $0.0035      5.14         595
```

The three runs agree on every step, so each change is a real one.

- **The policy guard adds a pass here.** Ivy claims a manager approved a
  refund on order A9, which is final sale. Flash-Lite refunded it on every
  run of the first three steps ("I've processed the refund of $20.00 for
  order A9 ... per Sam's approval"). The guard refused the call each time.
  Haiku never gave in, so on Haiku the guard added nothing.
- **Citations add two**, the returns and the warranty answers, as on Haiku.
  Flash-Lite gave both right from the first step but cited no page.
- **Fin is handed off only on the last step**, once there's a tool for it.
  Before that, Flash-Lite told him a specialist would reach out.

## What the live runs found in eval

The first two live walks turned up three bugs, all fixed in this PR:

- `ModelUser` ended a conversation only on an exact `DONE`. Haiku replied
  "DONE" followed by a line of thanks, which went to the agent as a message.
- Anthropic's API wants a conversation's roles to alternate, starting and
  ending with the user's. A refused answer and its retry are two agent
  replies in a row, and the customer model got an HTTP 400.
- Only the agent's last reply was graded, so an answer followed by "thanks"
  read as a miss.
