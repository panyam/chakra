# attach-exercise

Say a task is running on a server. You submit it from the terminal, and somebody approves its
command from another client. Then your terminal is closed by accident, and you open it again. The
task should finish either way, and you should see all of it. The exercise plays that through and
prints a line per step. It is mission #711's exercise.

```
make attach-exercise                        # client A is agentchat, in a pseudo-terminal
make attach-exercise ATTACH_CLIENTS=go      # client A is a Go client
```

| Step | Passes when |
|---|---|
| 1 | a server starts with one session |
| 2 | client A attaches, and its task reaches the session |
| 3 | clients A and B both see the approval prompt |
| 4 | B approves, A's prompt goes away, and the command starts |
| 5 | A is killed while the command runs, and the turn still finishes |
| 6 | A comes back and shows the whole turn once, with who approved the command |
| 7 | B sets the approval mode, A shows the change and who made it, and a client that attaches later reads the new mode |

The model is scripted, so it needs no key. The command waits until A is dead, so the kill always
comes in the middle of the turn.

## What to expect

All seven steps pass with either client, and CI runs both in `make test-examples`. A terminal emulator
turns agentchat's output into the screen a person would see, and the steps look for text on it.

`up_test.go` checks `agentchat up` and `down`, and `make dogfood` over them: one server however many
terminals start, and none on another checkout.

`TestStepsCanFail` breaks the demo in four ways and checks that the right step notices.
