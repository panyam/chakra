# ui-builder

A user asks an agent to move a button. While the agent works, the user drags the same button
somewhere else. Whose change is on the screen at the end? This example measures that. It is mission
#605's exercise.

```
make ui-builder-exercise                     # a scripted model, no key
make ui-builder-exercise LIVE=gpt-5.4-mini   # a connection in ~/.agentchat/exercise-agents.json
make dev                                     # the page, on http://localhost:8097/
```

`UI_HTML=<file>` writes the final screen to a file. `UI_PROFILE=<file>` picks another config.

## The screen

The screen is a tree of components in JSON (`doc.go`). `catalog.go` lists the components and their
props. If an edit breaks the catalog's rules, nothing changes, and the model reads why.

The agent has five tools: `read_tree`, `add_component`, `move_component`, `set_prop` and
`remove_component`. The user makes the same four edits by hand. An edit gives a position as the
sibling to go after, because an index can point at the wrong place once somebody else edits.

`render.go` turns the tree into HTML. The exercise renders it after every edit, and checks that each
component shows up.

## The session

The script makes 14 requests on one growing screen (`session.go`). In requests 4 to 10 the user also
edits by hand. That edit happens after the model has sent a call and before the tool runs, so the
model can't have seen it.

| Request | The agent | The user, just before | The agent's edit |
|---|---|---|---|
| 4 | relabels `save` | moves `save` | runs |
| 5 | relabels `email` | relabels `email` | held back |
| 6 | moves `cancel` | moves `cancel` | held back |
| 7 | adds a section | renames the screen | runs |
| 8 | removes `news` | relabels `news` | held back |
| 9 | styles `delete` | removes `delete` | held back |
| 10 | adds a component after `email` | moves `email` | refused, since `email` isn't there |

`agent.DocGuard` decides (#612). Each edit gives the version of the screen that the model last saw.
If the user changed the same thing since, the edit doesn't run, and the model reads what changed. If
the user changed something else, the edit runs, and its result lists the user's changes.

The user edits at another moment in the last three requests, so the agent's edit doesn't run into it.

| Request | The agent | The user |
|---|---|---|
| 12 | adds a section, then a `pay` button | adds `pay` between the two |
| 13 | adds a section, and is finished | renames that section |
| 14 | turns off "the toggle I just renamed" | renamed it before asking |

`DocGuard.StepStage` covers these (#614). Before each model call it adds a note with the user's
changes and the screen's new version. The user's edit makes no model call itself. The exercise checks
that every edit by hand is in what the model reads at its next call.

"The same thing" is one prop, or the component's place. Removing a component counts as changing
everything in it (`touches` in `doc.go`).

The user makes 9 changes during a request, and all 9 survive on the scripted model. `expected.go` would list a loss we know
about, and a scripted run fails when it differs from that list in either direction.

A live run never fails on its results. A model may also skip the call that the user's edit waits
for, and that change then prints as "not reached".

## The page

`make dev` serves it on :8097. Pick a sample request and press Send. Then click a component and
change it while the agent works. The scripted model knows only the sample requests, and waits 1.5
seconds before each reply so that you have time. `make dev DEV_LIVE=<connection>` takes any request.

Dragging isn't built. Use the Up and Down buttons and the "inside" list to move a component.
