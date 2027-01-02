# Where behavior hooks in

We use this map to decide where a new behavior goes, such as compaction, an
injection, a tool rewrite or a new approval rule. A turn passes through six
hook points, in order, and each one has its own shape. To answer most "where
should this go" questions, find the point the behavior needs. Then decide
whether its output joins the record or only the model's view.

Every PR says at the top which hook it uses and why (see `AGENTS.md`).
Sometimes no hook point on this page fits a change. Then the PR calls that out
as its main decision, and updates this page in the same PR.

## The six hook points

| Point | Runs | What hooks in today | Shape | Code |
|---|---|---|---|---|
| **Turn start** (host, Runner) | once per turn, before the first model call | `Extension.TurnStart`, the host's `MessageScreen` chain, run on the message as written to flag or block it before it joins history (#83). `JudgeScreen` asks an LLM, and `ClassifierScreen` scores the message with a classifier model, such as one served by TEI (#542). Then `InputTransform`s (agentsmd's `@rule` mentions), durable `ContextStage`s (event injection), the user message, transient `ContextStage`s (memory summary, recall), `PromptSection`s; in the Runner, `RunnerConfig.TurnStart` hooks, whose messages go at the front of every call of the turn and never join the record, for a caller with no host such as an eval (memory's recall, #420). `PolicyGate.TurnStart` is one that shows nothing. It hands the gate the user's new message, so a policy rule can ask for the user's yes before a write (#568). Before any of these, the host sets the turn's id and its cancel func, so `App.CancelTurn` can end the turn from another goroutine. With `turnWaitServersSec`, it then waits for servers still on their first connect, so their tools are on the first call (#678). The id is `TurnOptions.ClientMessageID`, or a generated one (#553) | in the host, one ordered pipeline with two phases; in the Runner, an ordered list | `host/app.go` `RunTurn`, `host/contextpipeline.go`, `turnstart.go` |
| **Before each model call** (Runner) | every step | the step chain: `Compactor` (turn scope), `Selector` (request scope), then `StepStages`, first `ToolSearch.StepStage` offering the pinned tools and the ones this turn's `search_tools` calls found (#638), then the host's step-budget note and its step routes (`connections.stepRoutes`), then extensions' `StepStages` (agentsmd's instruction files found mid-session), `NewStuckDetector` where a caller adds it (#278), on the host through `WithStepStages` (#658) or the config's `stuck` block (#661), whose policy can send that call a view with the repeated steps removed (`CollapseStuckSteps`, the graph-query preset's `FirstStuck`, #330), `Slots.StepStage` showing the named state slots after the history (#279), `memory.NewRetrievalStage` for context gathered before the first call (#280), and `DocGuard.StepStage`, which tells the model what others changed in a shared document since it last looked (#614); a request stage may also set one call's `Generation`, such as its thinking `Effort` (codeq's effort ladder, #375); the host's last stage offers each connection its own tools (`ConnectionTools`, #769); also the tree budget | one ordered chain, run by scope: session, turn, request | `stepstage.go`, `runner.go` `Run` |
| **While the model replies** (Runner) | each time a step's reply gets more text, before that text is shown | `RunnerConfig.ReplyChecks` (#24): pass, stop the reply and ask again with a note, or stop the turn with `ErrTurnStopped`. A stopped reply's text stays out of the record, its tool calls never run, and `EventTextWithdrawn` tells the surfaces to take it back. The Runner sends that event itself when a reply goes silent (#796) or is cut off (#806), then makes the same call once more in the same step. `RunnerConfig.HoldReply` (the config's `holdReply`) keeps text back until the checks pass it, one sentence or one whole reply at a time, and a check can then rewrite it (#629). In the host, an extension that implements `ReplyChecker` contributes them, for the main agent only. `NewLoopCheck` stops a model stuck on one phrase, and nothing turns it on by default. `ClassifierReplyCheck` stops a reply a classifier model blocks. It needs `HoldReply`, and the host adds it from `screening.classifier.replies` (#830) | a `ReplyCheck` func | `replycheck.go`, `replyhold.go`, `replyloop.go`, `silentreply.go` |
| **Around each tool call** (Runner) | every tool call, in parallel | `ToolMiddleware`: the host's auditor, which stores each policy decision in the run for `host.ExportAudit` (#639), `ToolSearch.WrapToolCall` refusing a tool that isn't loaded (#638), spotlight, extension middleware, critique, the permission gate (with `ApprovalClassifier`s, `ApprovalRenderer`s, `ApprovalChooser`s, and the skill grants the host passes as a `GrantFunc`, #187); offloading wraps the tool source at the end of the chain, and moves out text over its threshold and any image, audio clip or blob over 1 MB, which `read_tool_result(part=N)` fetches back as the item itself (#2). `DocGuard` also wraps a tool source, for edits to a document that the user changes too. It checks each edit against what others changed since the version the model last saw. It runs the edit on the current version, or answers with what changed (#612). A middleware's `DenyToolFree` refusal costs no step when every call of the step is refused free, up to `MaxFreeRefusals` (#281). A `FreeResult` answers a call with text the model reads as the result, and costs no step under the same rule (#316). An `EndTurn` answers a call and ends the turn once the step's calls finish, with no further model call, and a `Team`'s `transfer_to_<name>` tools return it (#481). An `AddFunc` tool can return any of the three itself. `NewRepeatCache` uses `FreeResult` to answer a repeated idempotent call from the turn's first answer (#317). `ext/exec`'s `CheckAfterWrite` runs the operator's checks, such as `go vet ./...`, after a write and adds their report to its result (#371). A middleware sees its step's other calls in `ToolCallInfo.StepCalls`, so the checks run once after the step's last write (#411). Its `Formatters` rewrite a written file before the checks run, and `ext/lsp`'s write report also names new problems in files the write didn't touch (#430). `Taint`'s `Track` notes each tool whose output is untrusted, and its `Classify` makes `TieredApproval` ask before any destructive call once some is in context, under every mode (#30). `CombineClassifiers` merges it with the extension classifiers, and the host's `approval.taintGate` turns it on (#531). `StripHiddenOutput` removes hidden characters from tool output (#83). `ClassifierToolMiddleware` scores tool output with a classifier model, long text in windows, and withholds or flags it (#830). It goes outside `StripHiddenOutput`, so it scores what the model reads. `PolicyGate` asks a `PolicyDecider` about each call, with the principal and the session's facts, and denies before the call runs. It decides one call at a time, and counts an allowed call while it runs, so a rule over counts holds within a parallel step (#562). `SpanRecorder` puts each decision on its call's `agent.tool` span, and `Recorders` sends a record to several recorders (#563). The facts include the user's latest message and the calls since it, once the gate's `TurnStart` hook runs (#568). The decider is a Go function, or Cedar policies through `ext/policy/cedar` (#561). It goes last and runs the permission gate itself (`PolicyGateConfig.Approval`), so a call the policy forbids never reaches a human (#541). A decision can also be "ask", and the permission gate then puts one question to the user. `PolicyRequest.Reaches` says what the call touches outside the session, as each tool's `ReachFunc` reports it (#737) | one ordered chain, gate last | `toolmiddleware.go`, `approval.go`, `host/app.go` |
| **Turn end** (Runner) | each time the model answers without calling a tool, before the answer is accepted | `RunnerConfig.TurnEnd` hooks (#150): accept, refuse with a message (a system note, or a user message with `AsUser`) so the loop takes another step, or stop the turn on the refused answer with `ErrTurnStopped` (#222). In the host, an extension contributes them through `Extension.TurnEndHooks`, for the main agent only, and the host keeps a stopped turn in history (#223). A verdict can also accept an answer and mark it `Unverified`, and `TurnResult.Unverified` holds each reason. The workspace file's `practices` are hooks here. Each one runs a check, such as the tests, and sends the model back a few times at most (#691). `practice.Screenshot` is one that asks a vision model whether the layout in a picture is broken (#613). A Continue with `Free` costs no step, up to `MaxFreeRefusals` (#281) | an ordered list, first refusal wins; runs before `ResponseSchema`'s finalize | `turnend.go`, `runner.go` `Run`, `host/extension.go` |
| **Signals and events** | between steps (signals and critical events), and between turns (events) | `SignalPolicy`, `Interruptible`, `PreemptGrant`; the host's injection and trigger policies, fed by server event streams and by in-process code through `App.Deliver`, with `App.Settle` waiting until delivered events are handled and any proactive turn they started has finished (#359). Events reach the model at turn start. An event whose hint says `priority: critical` also reaches it before the next model call of a running turn, through the host's `host.inbox` step stage, so a user's change made mid-turn doesn't wait (#383). A message from another session arrives through `App.DeliverMessage` and waits in the same inbox. It reaches a running turn like a critical event, and an idle session starts a turn for it. `TurnRequest.Starter` is `event` or `session` for a turn that the user didn't start (#736). That holds in a trigger's turn too, since a worker runs the trigger turns and the event reader keeps reading (#400); an `Announcer` extension posts `HostMessage` lines to every surface, a `RunRestorer` extension rebuilds the state it keeps for a session when the session resumes or attaches a run (#279), a `ProcessReporter` extension streams a running process's output to the surfaces as `HostProcessOutput` and never to the model, and a `TurnEnder` extension hears that a turn ended before the surfaces do, whether it finished, ended partial or failed | separate fields | `signal.go`, `injection.go`, `triggers.go`, `host/inbox.go`, `host/events.go`, `host/messages.go` |

A tool or a middleware can call another tool from inside its own call, with
`CallTool` (#640). The inner call goes through this same chain, so a policy
and the audit see it, and its id is the outer call's with a number, such as
`c4/1`. The model never sees it. Only a read-only tool can be called this way,
since the gate orders its questions by the model's own calls. A `PolicyDecider`
can't use it, because the gate decides one call at a time. The helpdesk
example's refund guard is a middleware for that reason
(`examples/agents/helpdesk/refunds.go`).

Two things are deliberately not hooks. Forking and delegation are tools (a
sub-agent is a `ToolSource`), so the model decides when they happen, as A8
asks. A remote A2A agent is a `ToolSource` too, through `ext/a2a` (#78). So is a program's own Go tool. It joins the host's tools through `host.WithToolSource` (#657). A server's resources and prompts reach the model the same way, as
tools its `ClientSource` adds with `WithResourceTools` (#490). A file argument
(SEP-2356) is filled in on that path too, by `WithFileInputs` (#492). Elicitation is a request/response seam (`ElicitationUI`), not
an event, so it has its own path to the surfaces. A server's sampling request
(`sampling/createMessage`) uses that path too. The host asks the user through
it, then the session's provider answers (`host/sampling.go`).

Some behavior wraps a whole turn rather than hooking into one. Say a caller
runs the same question three times and keeps the answer most runs agree on.
None of the six points sees the other runs, so the caller loops around
`Runner.RunTurn` itself. `Consensus` is that loop (`think/consensus.go`). It runs
the turn several times, votes on the answers, and reports a split vote. The
caller decides what a split means, such as asking a bigger model. In an eval,
the loop goes in a ladder step's `eval.Driver`. analyst's vote step and its
frontier step work this way (`examples/agents/analyst`, #356).

`Cascade` (`think/cascade.go`, #21) is the other loop of this kind. It runs a cheap
tier's turn, checks the answer, and runs the next tier only when the check
fails. A tier can be a single turn or a `Consensus` vote. The check can read
`TurnResult.Logprobs`, which a turn carries when its `Generation` asks for
them (#18). It also gets the request, so it can ask a judge model whether
the answer fits the question, and the judge's tokens count in the result
(#467). wordprob's cascade ladder puts it in a driver.

To read or save the exact request of a model call, wrap the provider. A
`StepStage` runs before the request is complete, so it can't see all of it.
`agentchat exec --save-requests` wraps every connection this way, through
`host.WithProviderBuilder`, and `benchmarks/replay` sends a saved request again
with one thing changed (#769, `surfaces/savedrequest.go`).

A surface can also drive an extension's process directly, outside any turn.
An extension that implements `ProcessController` lets the user resize a
terminal process to fit a view and type into it (`App.ResizeProcess`,
`App.WriteProcess`, and the `ResizeProcess` and `WriteProcess` RPCs, #218).
These calls come from the user rather than the model. So they don't pass the
approval gate, and what is typed doesn't enter the model's context. It's the
reverse of `ProcessReporter`, which sends output from the extension to the
surfaces (`host/process.go`).

A surface can also read and write the session's event log outside any turn.
Say a web client loses its connection and the host restarts before it comes
back. `App.SubscribeFrom(cursor)` sends the events after the last
`HostEvent.Cursor` the client saw, from the RunStore and then live, and
`HostEvent.TurnStart` lets it replay the turn it came back into (#681). A
server on the host keeps its own entries, such as a receipt for a message or
a refusal, with `App.Record`. The record joins the log in order with the
agent's events and replays like them (#682). Neither reaches the model,
since both act on the log and not on a turn (`host/subscribe.go`,
`host/records.go`).

Every surface hears about a slash command that changes the session. Say a phone runs
`/provider claude` while a terminal shows the same session. The command sets
`CmdResult.Changed`, and `App.DispatchWith` emits a `HostSessionUpdated` with
the new settings and the client's label. An extension's own command does the
same by setting `Changed`, as `/undo` does. A read-only command leaves it empty,
and only its caller gets the result. The label (`By`) is also on a user's
message and on an answered ask. It is for people, so no hook, policy or model
reads it (`host/settings.go`, #707, #708).

A command doesn't go through the inbox. The model reads the inbox, at the start
of a turn or between steps. A command is for the host, and `/provider` has to
work in the middle of a turn and answer its caller right away. So two clients'
commands can overlap. The model and the approval mode each change under one lock
(`App.switchMu`, #760), and a command that changes another setting needs the
same care. A queue per session would cover them all (#786).

A user command can also widen what an extension's tools may touch. Say the
user types `/add-dir ../sibling` mid-session. `App.AddRoot` calls `AddRoot`
on every extension that implements `RootAdder`, in registration order. Then
it declares the new root to MCP servers through `SetRoots` (#506). `ext/files`,
`ext/exec`, `ext/git`, `ext/lsp` and `ext/agentsmd` implement it. If one refuses, the extensions before it
get `RemoveRoot`, and the host declares nothing. No turn point fits, since the
change belongs to the session. The model can ask for one too, with the
`add_folder` tool, and the permission gate puts it to the user (#732,
`host/folders.go`). A tool call already running may still see the old roots
(`host/roots.go`).

The host lists an extension's tools once and keeps the list. An extension whose
list changes mid-session implements `ToolsChanger` and calls the function it
gets, and the next step lists every source again. `ext/git` does so when the
agent runs `git init` (#732).

An extension can offer each model different tools, through `ConnectionTools`.
Say one model writes patches well and another does better with exact replacements.
`Tools` lists every tool any connection may get. Before each model call, after
step routing, the host asks `ToolsFor` which of them to offer. `ext/files` picks
the edit tools this way, from the connection's `editTools` (#769,
`host/connectiontools.go`).

An extension says what a call touches through `ReachReporter`. Say the model
calls `read_file` on `~/.zshrc`. `ext/files` reports a path outside the
session, and the policy gate shows that to the policy before the call runs. The
permission classifiers can't do this job. They say how much a call changes, and
a read outside the session changes nothing. The caller's own tools report
through `host.PolicyConfig.Reach`. A report can also say that the call only
reads the thing (`Reach.ReadOnly`), and `approval.readable` lets such a read
through. A reporter only describes a call. It can't
allow or refuse one (#737, `reach.go`, `host/policy.go`).

## A turn, end to end

```mermaid
flowchart TD
  subgraph HOST["Turn start (host)"]
    H1["Extension.TurnStart"] --> H2["InputTransforms"]
    H2 --> H3["durable ContextStages: injected events"]
    H3 --> H4["user message"]
    H4 --> H5["transient ContextStages: summary, recall"]
  end

  subgraph RUN["Runner.Run"]
    R0["system prompt: Instructions / PromptSections, once"] --> R1["TurnStart hooks, once"]
    R1 --> S1
    subgraph STEP["each step: before the model call"]
      S1["tree budget: charge one step"] --> S2["list tools"]
      S2 --> S3["session stages: append to the record"]
      S3 --> S4["turn stages: Compactor, rest of turn"]
      S4 --> S5["request stages: Selector, step-budget note"]
      S5 --> S6["Provider.Stream: events out, and ReplyChecks read the text so far"]
    end
    S6 -->|"a check stopped the reply: note, next step"| S1
    S6 -->|"no tool calls"| E1["turn-end hooks: accept or refuse"]
    E1 -->|"accepted"| F1["structured finalize, if ResponseSchema"]
    E1 -->|"refused: system note, next step"| S1
    S6 -->|"tool calls"| T1
    subgraph TOOL["each tool call, in parallel"]
      T1["spotlight"] --> T2["extension middleware"]
      T2 --> T3["critique"]
      T3 --> TP["policy gate: a PolicyDecider (Go func or Cedar) allows, asks or denies, by call, reach, principal and session facts"]
      TP --> T4["permission gate: rule / mode, then chooser or ask"]
      T4 --> T5["OffloadingSource: big results become stubs"]
      T5 --> T6["MultiSource: the tool"]
    end
    T6 --> G1["append tool results"]
    G1 --> G2["signals: SignalPolicy, then a durable note"]
  G2 -.->|"a tool returned EndTurn: turn ends"| P1
    G2 -->|"next step, up to MaxSteps"| S1
  end

  H5 --> R0
  F1 --> P1["host: keep messages, persist, HostTurnDone"]
  CT["App.CancelTurn"] -.->|"rolled back, HostTurnCancelled"| P1
  G2 -.->|"MaxSteps hit: partial turn kept"| P1
  S4 -.->|"still over budget after step 1: partial turn kept"| P1

  EV["events: servers, App.Deliver, tasks, sub-agents"] -.-> INB["host inbox"]
  MSG["a message from another session"] -.-> INB
  INB -.->|"turn start: all of it"| H3
  INB -.->|"mid-turn: messages and critical events"| S3
  EV -.-> TRG["trigger policy"]
  TRG -.->|"starts a turn"| H1
  MSG -.->|"idle: starts a turn"| H1
```

Solid arrows are one turn. Dotted ones are inputs that arrive from outside a
turn and wait for the next one.

## Record or view

Each hook says how long its messages live. A mix-up fails silently, and the
damage compounds from turn to turn. There are three lifetimes.

- **Session** messages form the record. Each one joins history and persists,
  and every later step and turn sees it. The user message, injected events,
  assistant replies, tool results and signal notes are record.
- **Turn** messages last for the rest of this turn and then drop. The host's
  transient stages put the memory summary and recall here. A compaction summary
  from the Runner's turn stage lives here too.
- **Request** messages reach one model call. A narrowed tool list and the
  step-budget note live here.

The host keeps session and turn apart at turn start (`durable` and `transient`
in `contextPipeline`). The step chain names all three as `StepScope`
(`ScopeSession`, `ScopeTurn`, `ScopeRequest`), runs stages in that order, and
refuses a session stage that rewrites the record instead of appending to it.
`TurnResult.Messages` holds the turn's record. It leaves out messages that
only went to the model's view, so a compaction never shrinks the record.

Suppose a hook writes a view message into the record. The next turn re-injects
it, and later it gets summarized alongside real conversation. Now suppose a
hook keeps a record message only in the view. Then the record loses the reason
the model did something. So a new hook says which one it produces.

## Order inside each point

The order within a point is deliberate. The code gives the reason for each
order next to it.

- At **turn start**, the inbox (events and messages) comes first, then the user message, then summary
  and recall, then compaction in the Runner. Recall sits closest to the user
  message because it is the most specific to this turn. See `contextPipeline`.
- Among **tool calls**, middleware that rewrites arguments goes before the
  gate, so the gate and its prompt see the arguments that will actually run.
  Critique also goes before the gate. Critique is automated, so when it refuses
  a call, the call never reaches the human. The gate goes last. Offloading
  wraps the tool source at the end of the chain. So when a result is big,
  middleware that reads it (`AfterToolCall`) sees the stub instead of the full
  text.
- The calls of a step run in parallel, and the permission gate asks about them
  in the model's order. Some writes need no question, and they wait at the gate
  until the step's questions are answered. After a no, the step's other writes are
  held, except those the user already approved, and the model may send them
  again (#777). Suppose it answers with some of them never sent again. Then the Runner lists them once,
  ahead of the `TurnEnd` hooks, and the turn goes on (#810). So every call has to be able to reach the gate. Don't hold a
  lock while calling `next`. It keeps the sibling calls from getting there,
  and the gate waits 10 seconds for them before it goes on.
- `DocGuard` wraps a tool source, so it runs after the gate. The user can
  change the document while an approval prompt is open, and a middleware
  before the gate would have checked too early (#612).
- For **signals**, tool results are appended before any signal note. Providers
  pair a tool result with the assistant call right before it.
- **While the model replies**, the checks see new text before the surfaces do,
  so the piece that fails a check is never shown. The stopped text leaves the
  record and only the note is left. So the next call can't copy the fault from
  its own context, and the note has to make sense without the reply. A retry
  counts as a step, and `MaxReplyRetries` ends the turn when the model keeps
  failing. Under a sentence hold, the sentences already shown stay in the
  record, since a listener heard them.
- At **turn end**, hooks run before `ResponseSchema`'s finalizing call, so the
  finalize only builds a structured answer from an accepted one. A refusal's
  message goes into the record as a `RoleSystem` note in `TurnResult.Messages`,
  because the reason the model kept going has to survive the turn. The refusal
  causes an extra step, and that step counts against `MaxSteps` and the tree
  budget. So a hook that never accepts ends the turn with `ErrMaxSteps` instead
  of looping.

## Choosing a hook

Ask these in order.

1. **Does the model decide when it happens?** Then it's a tool, not a hook.
2. **Is it about the user's input, or context for the whole turn?** Turn
   start. Durable stage if the session should remember it, transient if not.
   A caller of the Runner with no host, such as an eval, uses a
   `TurnStartHook` for transient context. It runs once, and its messages go
   at the front of every call of the turn (#420). Ranked snippets kept under
   a token budget go through `memory.NewRetrievalStage` instead (point 3).
3. **Does it need to see or change what one model call sends** (messages,
   tools, budget, grammar, which provider answers it)? A `StepStage`, before each
   model call; an extension contributes one through `Extension.StepStages`.
   `ToolSearch` narrows the offered tools this way, and the host's `toolSearch`
   block turns it on (#638).
   Pick its scope by how long its output should live. A stage can route a
   call to another provider through `StepView.Provider`. Like the tool set,
   that route has request scope only, so the next step starts back on the
   configured provider. `StepView.Guided` works the same way for the
   decoding constraint. A request stage may switch or clear the turn's
   `ResponseGuided` for one call. `StepView.Generation` works the same way for
   the call's temperature, seed and penalties (#278).
   A stage reads this turn's record on `StepInfo.Turn`, which compaction never
   shrinks, and sends an event to the surfaces with `StepInfo.Emit`. A stage
   that returns an error wrapping `ErrTurnStopped` ends the turn with a
   partial result, before the call, as a turn-end stop does. Any other error
   fails the turn. `NewStuckDetector` uses all three. It splits the turn's
   record into one `StepRecord` per step, so a TurnEnd continuation counts as
   what came back from a step with no tool call. Context a turn gathers
   before its first call, such as a repo map or a database probe, goes
   through `memory.NewRetrievalStage` (#280). Its `Principal` tells each retriever who is
   asking, so search can leave out what they may not read (#637). It is a turn stage that acts on step 1,
   so jaala and other callers of the Runner get it without a host, and the
   host gets it through `Extension.StepStages`. Use a transient
   `ContextStage` instead only for context that needs the host's state, as
   memory recall does.
4. **Does it act on one tool call** (its arguments, whether it runs, its
   result)? Tool middleware, placed by the ordering rules above. When a
   written rule decides whether a call may run, it goes in a `PolicyDecider`
   for `PolicyGate`, as a Go function or as Cedar policies through
   `ext/policy/cedar`. When a human
   makes the decision, it goes through the gate, not through new middleware.
   The gate takes an `ApprovalClassifier` to judge a call from its arguments,
   an `ApprovalRenderer` for the question, and an `ApprovalChooser` to approve
   part of a call. Either can wrap changed lines in `host.FenceDiff`, so a
   browser colors them.
   When the call edits something the user may be editing too, wrap its tool
   source in a `DocGuard`.
   Add its `StepStage` too, so the model hears of a change before it plans
   the next edit (point 3). `ext/files` does both for files on disk, with a
   content hash as each file's version (#780).
5. **Can it tell from the first part of a reply that the rest is no use?** A
   `ReplyCheck` stops the reply there and asks again. It sees text only.
   Judge a call's arguments in tool middleware, and a whole answer at turn
   end. A voice session doesn't pass through it (see "In a voice session").
6. **Does it judge whether the turn is finished** (tests still red, a
   required artifact missing)? A `TurnEndHook`, which can send the model back
   with a message, or stop the turn when asking again won't help. If one check
   decides it, write a practice instead (below).
7. **Does it react to something outside the turn** (a server event, a child
   agent)? Signals and events.

A host that wants several of these at once for a common kind of agent can
start from a preset. `presets.GraphQuery` (#300) wires a grammar, a retrieval
stage, a ledger in slots, a stuck detector, the repeat cache, a cap on tool
steps and a turn-end check from the host's parts, and returns a plain
`RunnerConfig`. Its stages have exported names, so `presets.Replace` and
`presets.Remove` change one of them, and the host appends its own.

A host's own presets are in `surfaces/presets` (#811). One holds a prompt, a limit on tools, and
workspace settings, and adds no hook. It changes the config and the workspace file before the
host is built. `Config.ReadOnlyTools`, behind the `reviewer` preset, filters the tool source under
the Runner. So a hidden tool is neither offered nor callable.

## In a voice session

A speech-to-speech model keeps one connection open for a whole call and runs its own loop.
`Runner.RunRealtime` drives it (#625), and only some hook points exist there.

| Point | In a session |
|---|---|
| Turn start | `TurnStart` hooks run for each message from the caller, once its words are known. A reply that the caller cut off has only the words they heard. Hooks can't add messages |
| Before each model call | none. The model calls itself |
| While the model replies | none yet. `ReplyChecks` and `HoldReply` are refused |
| Around each tool call | the same as in a turn: `ToolMiddleware`, a policy gate, approval |
| Turn end | none |
| Signals and events | a child's signal goes to the model with the tool's result |

The caller can talk while a tool runs. Each result goes to the model as soon as its tool is done, and
the model speaks about it at the next pause. `RunnerConfig.RealtimeTools` changes that for one tool:

```go sketch
cfg := agent.RunnerConfig{RealtimeTools: map[string]agent.RealtimeTool{
	"search_flights": {StopOnSpeech: true},            // cancelled when the caller speaks
	"fraud_check":    {Result: agent.ResultInterrupt}, // cuts the model off
	"log_note":       {Result: agent.ResultSilent},    // no reply about it
}}
```

Some settings can't work in a session. `RunRealtime` returns an error that lists the ones you set.

## Practice, policy or plain hook

Suppose a project wants its agent to run the tests before it says "done", and never to push to
`main`. The first rule judges a finished answer, and the second judges one call. They go in
different places.

| You want | Write | Runs | Who sets it |
|---|---|---|---|
| work that isn't done to go back to the model | a practice (`practice.Check`) | at turn end | a project, in the workspace file's `practices` |
| a call allowed, asked about or refused | a policy (`PolicyDecider`) | before the call | whoever runs the agent |
| anything else at turn end, such as stopping the turn | a plain `TurnEndHook` | at turn end | the program, in Go |

A practice can't allow or refuse a tool call, and a policy never sees the answer. A new kind of
check is a Go function in `WorkspaceConfig.PracticeKinds`, and the JSON gives only its name (A8).
Practices run for the main agent only. They don't run when a tool ends the turn with `EndTurn`, and
`BuildApp` refuses them in a config with a team.

## How this point got its chain

Before #7, each feature at the before-each-model-call point had its own
`RunnerConfig` field. Those fields were `Selector`, then `Compactor`, and
`Compactor` ran before step 1 only. Their order was the order of lines in
`runner.go`. Then mid-turn compaction, the step-budget note and mid-turn
injection all wanted this point, so #7 gave it one chain instead of three more
fields. `Compactor` and `Selector` became its built-in first stages and kept
their fields.
Mid-turn injection would be a `ScopeSession` stage, but nothing needs it yet.
