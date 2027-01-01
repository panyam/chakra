# exec

The operator names the commands an agent may run, and the model chooses among them.

```mermaid
flowchart LR
  M([model]) --> T["run_* / shell / exec_command"]
  T --> G{approval gate}
  G -->|allowed| S["sandbox<br/>Seatbelt or bwrap"]
  G -->|denied| X([refused])
  S --> P["process group<br/>argv, no shell"]
  P -.->|network| PX["local proxy<br/>per-host allowlist"]
  P --> R([result: exit code, output])
  W([a file write]) --> C["formatters, then checks"]
  C --> R2([report added to the write's result])
```

| Surface | Config | Tools | Judged by |
|---|---|---|---|
| Allowlisted commands | `Config.Commands` | one `run_<name>` each | the spec's annotations |
| General shell | `Config.Shell` | `shell` | prefix rules, per call |
| Long-running processes | `ShellConfig.Processes` | `exec_command`, `write_stdin`, `list_processes`, `kill_process` | prefix rules, per call |
| A command the host runs itself | `Config.Commands`, `Source.RunCommand` | none | none; operator-written |
| Checks after writes | `Config.Checks`, `Config.Formatters`, `Config.Writes` | `set_checks`, with `CheckSwitch` | none; operator-written |
| Network by host | `Config.Network` | none | the proxy, per host |

## Item 1: Let the operator name commands, and the model only pick

No tool parameter carries a command, binary, flag string or script path. Content the model read can carry instructions (see `agent.Spotlight`). If the model could name the process, one injected instruction could start anything.

```go
package main

import "github.com/panyam/chakra/ext/exec"

func main() {
	src, _ := exec.NewSource(exec.Config{
		Roots: []string{"/work/mcpkit"},
		Commands: []exec.CommandSpec{{
			Name:        "test",
			Argv:        []string{"go", "test"},
			Description: "Run the Go tests.",
			Args:        &exec.ArgPolicy{Max: 3, Match: `\./[\w./-]*(\.\.\.)?`, Paths: true},
			ReadOnly:    true,
		}, {
			Name:        "build",
			Argv:        []string{"go", "build", "./..."},
			Description: "Compile every package.",
			Reversible:  true,
		}},
	})
	_ = src
}
```

That registers `run_test` and `run_build`. No shell runs, so `;` or `$(` in an argument stays literal.

| `CommandSpec` field | Meaning |
|---|---|
| `Name` | tool name after `run_`; must match `[a-z][a-z0-9_]*` |
| `Argv` | command and fixed arguments; `argv[0]` resolved on PATH at construction |
| `Dir` | working directory; empty means the first root |
| `Description` | the tool description the model chooses by |
| `Args` | trailing arguments the model may add; nil means none |
| `AllowNetwork` | lets this command reach the network |
| `ReadOnly`, `Reversible` | safety annotations; see Item 2 |
| `Timeout` | overrides `Config.Timeout` |

## Item 2: Give each command its own tool

Annotations are per tool. With one shared tool, `go build` couldn't run unattended while `terraform apply` asks.

| Spec field | Annotation | Approval ladder |
|---|---|---|
| `ReadOnly` | `readOnlyHint: true` | auto-allowed from `agent.ModeReadOnlyAuto` up |
| `Reversible` | `destructiveHint: false` | auto-allowed from `agent.ModeReversibleAuto` up |
| neither | nothing declared | asks under every mode below `agent.ModeAlwaysAllow` |

An unclassified command counts as destructive, so it asks.

## Item 3: Judge the shell tool per call, with prefix rules

`Config.Shell` adds one `shell` tool that takes an argv. A `host.ApprovalClassifier` judges each call, so `git status` runs while `git push` asks. The longest prefix wins; ties go to the stricter rule.

| Rule decision | Gate disposition | Remembered as |
|---|---|---|
| `allow` | read-only: runs unasked from `ModeReadOnlyAuto` up | the matched prefix |
| `prompt` | destructive: asks below `ModeAlwaysAllow` | the matched prefix |
| `forbidden` | refused under every mode, with the justification | never |
| no rule | the tool's destructive default | the first two words |
| `escalate: true` | always asks, under every mode, outside the sandbox | never |
| arguments that don't parse | read-only, so the tool refuses them and the model reads why | never |

Construction tests each `PrefixRule` against its `Match` and `NotMatch` examples.

Models often send `command` as a string. A string holding a JSON array of strings, such as `"[\"git\", \"status\"]"`, is that array. Any other string is a script, run as `exec_command` runs one, so `"go test ./... | tail"` becomes `["bash", "-lc", "go test ./... | tail"]` and the rules judge each piece.

| Script handling for `["bash", "-lc", script]` | Result |
|---|---|
| split on `&&`, `\|\|`, `;`, `\|` | every piece must pass |
| any piece `forbidden` | the whole call is forbidden |
| `2>&1`, or `>`, `>>`, `1>`, `2>`, `&>` to `/dev/null` | dropped, since they write nowhere |
| `*` and `?` in a word | the words before it decide; `git pus?` asks, since it could become `git push` |
| `~` and `~/x` | the home directory |
| `"a\|b"`, a backslash before a plain character in double quotes | kept, as the shell keeps it |
| any other redirection, `$`, backticks, subshells | splitter gives up |
| `**`, `.*`, `[ ]`, `~name`, env assignments, comments, other backslashes | splitter gives up |
| splitter gave up | matches no rule, so the gate asks |
| why give up | a misread construct would hide its command from rules |

```mermaid
sequenceDiagram
  participant M as Model
  participant G as Gate
  participant S as Sandbox
  M->>G: shell [cmd]
  G->>S: run confined
  S-->>M: "Operation not permitted": retry with escalate?
  M->>G: shell [cmd], escalate, justification
  G->>G: always asks, never remembered
  G-->>M: runs unsandboxed: same dir, timeout, output caps
```

| Escalation fact | Value |
|---|---|
| sandbox-block signs | `Operation not permitted`, `Read-only file system`, network error with network off |
| escalated run keeps | workspace directory, timeout, output caps |
| escalated run drops | the sandbox |
| `forbidden` rule | still refuses an escalated call |
| under `exec.Unconfined()` | no escalation offered or treated differently |
| `shell`'s `argv[0]` | looked up on the launching process's PATH per call |

| `ShellConfig` field | Meaning |
|---|---|
| `Rules` | the prefix rules |
| `Timeout` | one run's bound; zero uses `Config.Timeout`; the model may ask for less |
| `AllowNetwork` | sandboxed runs may use the network |
| `Processes` | turns on the four process tools; nil leaves them off |

## Item 4: Run long-lived commands as session processes

`ShellConfig.Processes` adds four tools for dev servers, watchers and interactive programs. They carry Codex's names.

| Tool | Does | Judged as |
|---|---|---|
| `exec_command {cmd, workdir, yield_ms, tty, detach}` | runs `cmd` via `bash -lc`; output or a `session_id` | prefix rules, per script |
| `write_stdin {session_id, chars, yield_ms}` | types `chars`, or polls new output | read-only when polling; else asks, remembered per process |
| `list_processes` | running, and finished but unread | read-only |
| `kill_process {session_id}` | stops it and everything it started | reversible |

| `ProcessConfig` field | Default | Meaning |
|---|---|---|
| `Max` | 8 | processes running at once |
| `MaxOutput` | 1 MiB | output kept per process; oldest dropped first |
| `DefaultYield` | 10s | wait for output when the model doesn't say |
| `MaxYield` | 30s | longest wait a model may ask for |
| `StreamBudget` | 4 MiB | bytes streamed to surfaces per process; negative is unlimited |
| `AllowDetach` | off | offers `exec_command`'s `detach` |
| `StateDir` | `$XDG_STATE_HOME`, else `~/.local/state` | registry of detached processes |

| Behavior | Detail |
|---|---|
| sandbox | same as `shell` |
| `tty: true` | a pseudo-terminal (`creack/pty`), 120 columns by 30 rows |
| done | after its terminal output is read, at most 2s past exit |
| lifetime | the session, not the turn; `Extension.Close` kills them all |
| each read | output since the last call, cut from the middle past 16 KiB |
| missed output | a read says how much older output it lost |

### Streaming to surfaces

The extension implements `host.ProcessReporter` and `host.ProcessController`. None of this reaches the model.

| Fact | Value |
|---|---|
| batches | every 250ms or at 8 KiB, as `process-output` events by `session_id` |
| last batch | carries the exit code |
| tty batches | carry `TTY` and the terminal size; agentweb draws them with xterm.js |
| agentweb tty view | fits its panel, resizes the process, sends typed input |
| agentchat | resizes each tty process to its terminal, less the `[p1] ` tag |
| past `StreamBudget` | streaming pauses; the model still reads all output |

`host.Config.MaxEventLogRetention` bounds the host's event log by count, not per process.

### Detached processes

```mermaid
stateDiagram-v2
  [*] --> Running: exec_command detach (always asks)
  Running --> Running: session closes, Close leaves it
  Running --> Adopted: later session, same first root, start time matches
  Adopted --> Exited: exit code written by sh wrapper
  Running --> Exited
  Exited --> [*]: last output and exit code read
```

| Detached fact | Value |
|---|---|
| starts | in its own session, stdin from `/dev/null` |
| output | a log file beside its registry entry, outside the workspace |
| `Close` | leaves it running |
| sandbox | still applies |
| `write_stdin` with no chars | reads the log |
| `kill_process` | stops it |
| surfaces | no streaming |
| approval | every call asks, unless the rules forbid it outright |
| the ask | says the command keeps running after the session ends |
| network proxy | closes with the session, so proxied access ends then |
| exit code | an `sh` wrapper writes it through a parent-opened descriptor |

| Later session on the same first root | Does |
|---|---|
| reads | `<state>/chakra/detached/<hash of the root>/` at construction |
| keeps | entries whose process runs and whose start time matches |
| drops | a reused pid, and a gone process with no exit code |
| keeps until read | a process that exited between sessions |
| leaves alone | entries of a session still open, here or elsewhere |
| `list_processes` | shows them as "detached, from an earlier session" |
| typing | impossible; stdin is `/dev/null` |

Workspace file keys: `max`, `maxOutput`, `defaultYield`, `maxYield`, `streamBudget`, `detach`.

```json
"exec": {"shell": {"processes": true}}
```

## Item 5: Allow network by host, through the local proxy

`AllowNetwork` is all or nothing. `Config.Network` allows listed hosts only.

```json
"exec": {"network": {"allow": ["proxy.golang.org", "sum.golang.org", "*.npmjs.org"], "ask": true}}
```

```mermaid
flowchart LR
  C[command] -->|HTTP_PROXY, HTTPS_PROXY, ALL_PROXY| PX["proxy on 127.0.0.1<br/>HTTP, CONNECT, SOCKS5"]
  C -.->|Linux: own netns| BR["bridge on netns loopback"] --> US[proxy Unix socket] --> PX
  PX -->|listed host| NET([internet])
  PX -->|unlisted, ask| U{user}
  PX -->|unlisted, no ask| RF["refused; Announcer names the host"]
```

| Fact | Value |
|---|---|
| covers | `run_*`, `shell` and `exec_command` alike |
| `NO_PROXY` | loopback |
| `*.npmjs.org` | subdomains, not the apex |
| `ask` answer | goes through `host.Asker`, holds for the session |
| no `ask`, or headless | refused, and `host.Announcer` names the host |

| Limit | Why |
|---|---|
| under `exec.Unconfined()` the allowlist is advice | commands can ignore proxy variables |
| Linux needs `exec.HandleBridge()` first in `main` | the bridge is the host program re-run |
| `Network` refused under bwrap without it | construction says so |
| `Network` and `AllowNetwork` are exclusive | `AllowNetwork` already lets everything out |
| no read-only GET/HEAD mode | the proxy can't see methods inside HTTPS |

## Item 6: Check after each write

A model changes `money.Max`, and `cart.go` stops compiling. A check reports that in the write's result.

```go
package main

import (
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/ext/files"
)

func main() {
	fx, _ := files.New(files.Config{Roots: []string{"/work/shop"}})

	src, _ := exec.NewSource(exec.Config{
		Roots:  []string{"/work/shop"},
		Checks: []exec.CheckSpec{{Name: "vet", Argv: []string{"go", "vet", "./..."}, Extensions: []string{".go"}}},
		Writes: []exec.WriteSpec{
			{Tool: "edit_file", Paths: fx.WritePaths}, // fx is the files.Extension
			{Tool: "write_file", Paths: fx.WritePaths},
		},
	})
	_ = src
}
```

```mermaid
flowchart LR
  W[write succeeds] --> E{"path ends in<br/>a check's Extensions?"}
  E -->|no| D([result as is])
  E -->|yes| F["Formatters<br/>gofmt -w {file}"]
  F --> K["Checks, once per step,<br/>after its last write"]
  K --> N["only lines this write added"]
  N --> D2([report in the write's result])
```

| Check behavior | Detail |
|---|---|
| who writes checks | the operator; the model can't call or name one |
| runs when | a write succeeds and a path matches `Extensions` |
| sandbox | same as commands |
| passing | adds one line |
| failing | adds only lines this write added, ignoring line and column |
| baseline | the first write runs each check once before writing |
| `{file}`, `{dir}` | e.g. `./money/money.go`, `./money`, relative to the check's `Dir` |
| expansions | one run per distinct expansion |
| deleted or moved file | `{file}` skips it; `{dir}` skips a directory with no matching file left |
| parallel writes in one step | checks run once, after the last write |
| step wait | a write waits at most 10s for the rest of its step |
| other writes' results | say where the report is |
| step's calls | read from `agent.ToolCallInfo.StepCalls` |
| `go vet {dir}` | misses callers in other packages; `./...` sees them |

| Piece | Role |
|---|---|
| `CheckSpec` | `Name`, `Argv`, `Dir`, `Extensions`, `Timeout` |
| `WriteSpec` | `Tool` whose calls trigger checks, and `Paths` to read written files |
| `Config.Formatters` | rewrite a file before checks, e.g. `prettier --write {file}` |
| `Config.CheckSwitch` | offers `set_checks`; the model switches checks off and on by name |
| `Source.CheckAfterWrite` | the tool middleware |
| `Extension.Middleware` | hands it to a host |

| Formatter outcome | Result says |
|---|---|
| changed the file | read the file again before editing |
| failed, e.g. syntax error | the formatter's output |
| check mode (`gofmt -l`) | belongs in `Checks` instead |

| Also | Detail |
|---|---|
| why re-read | a hash-checking edit tool refuses stale content |
| expensive checks | belong in `Commands`, as tools |
| checks, no commands | valid; no tools unless `CheckSwitch` |
| `ext/lsp` | also reports problems after a write |

## Item 7: Permit arguments only through an anchored pattern

`Args` is nil by default: no arguments. Free-form arguments weaken the allowlist.

| `ArgPolicy` field | Rule |
|---|---|
| `Max` | most arguments; must be positive |
| `Match` | required; anchored end to end |
| `Paths` | every argument must resolve inside a root, through symlinks |

| Case | Outcome |
|---|---|
| unanchored `\./\w+` | would accept `./pkg;rm -rf ~` |
| flags mixed with paths | can't use `Paths` |
| `./agent/...` | passes; symlinks resolve on the longest existing prefix |
| a link out of a root | fails |

## Item 8: Never run unconfined by accident

`Config.Sandbox` confines every command. Nil selects the platform's backend and **fails construction when there is none**.

| Platform | Backend |
|---|---|
| darwin | `sandbox-exec`, a generated Seatbelt profile |
| linux | `bwrap` (bubblewrap), same write paths and denied reads |
| everything else | none; construction refuses |

`exec.Unconfined()` is the explicit opt-out, for a process already isolated, such as in a container.

| Profile | Rule | Why |
|---|---|---|
| writes | denied, then opened on roots and `WritePaths` | a missing path fails loudly |
| reads | open, then carved back by `DenyRead` | toolchains read all over the disk |
| network | loopback only, unless `AllowNetwork` | egress could post the workspace |
| darwin listen | can bind `0.0.0.0` | Seatbelt's `localhost` filter matches a wildcard bind |
| linux | read-only root, writable binds, tmpfs or `/dev/null` over denied paths | |
| linux network | own namespace, own loopback | a dev server isn't reachable by the next command |
| `.git/hooks`, `.git/config` | read-only, and `.git` can't be moved | git runs what they say outside the sandbox, on your next commit or push |

With reads open, the remaining risk is credential theft. `DefaultDenyRead` covers well-known credential paths, not all.

| Path setting | Value |
|---|---|
| `WritePaths` nil | `DefaultWritePaths`: temp dir, build and module caches |
| `WritePaths: []string{}` | roots only |
| so, by default | "outside every root" is not "denied" |
| `DenyRead` nil | `DefaultDenyRead` |
| `DenyRead: []string{}` | no read denied |
| `DenyEnv` nil | `DefaultDenyEnv`: names with `KEY`, `TOKEN`, `SECRET`, `PASSWORD` or `CREDENTIAL` |
| `DenyEnv: []string{}` | commands get every variable |

A command never gets a variable that matches `DenyEnv`, even one you let out of the sandbox. If a
command needs one, such as `GITHUB_TOKEN` for `gh` in CI, set `denyEnv` to a shorter list.

| Not covered | Why |
|---|---|
| on macOS, a command that sets out to read another process's environment | no `sandbox-exec` rule stops the `kern.procargs2` sysctl; `bwrap` does stop it on Linux |
| a token in the macOS keychain, such as `gh auth token` | commands can reach the keychain |
| the hooks of a submodule, or of a repository two folders below a root | only a root's own repository and those directly below it are guarded |
| `git config`, `git remote add`, `git push -u` | they write `.git/config`, so the model has to ask to run them outside the sandbox |

| Gotcha | Handling |
|---|---|
| darwin `/tmp` is `/private/tmp` | paths emitted resolved and as written |
| a rule naming only `/tmp` | would look in force and deny nothing |
| Ubuntu 24.04 AppArmor | can deny bwrap's user namespaces |
| container without `SYS_ADMIN`, `NET_ADMIN` | bwrap fails |
| container without `seccomp=unconfined` | bwrap fails |
| any of these | construction fails and names the cause |

## Item 9: Confine at the spawn, not around a ToolSource

Only the spawning code can confine a process. Confining in-process tools means isolating the agent, a deployment decision.

**Extension-owned subprocesses are out of scope, deliberately.** `ServerSpec.Command` (`ext/lsp`) and `client.CommandTransport` take no tool argument. That makes them sanctioned exceptions under A12 in `CONSTRAINTS.md`.

## Item 10: Treat the allowlist as intent, not a boundary

The approval gate is the primary defense. The sandbox matters most when commands run unattended.

**Most useful entries execute workspace code by design.** The allowlist constrains which program starts. The workspace files define what that program does.

| Entry | Runs |
|---|---|
| `make test` | whatever the Makefile says |
| `go test` | test code compiled from the repo |
| `npm run build` | the scripts in `package.json` |

Building a repository you didn't write runs its code. `ext/files` sharpens this: the agent can rewrite those files first.

**A generic binary with a loose `ArgPolicy` is close to a shell.** `git` with `Match: ".*"` reaches `-c core.pager=`, aliases and hooks, undetected. Keep patterns narrow; put the subcommand in `Argv`.

The allowlist states intent; the sandbox contains. `sandbox-exec` is deprecated and undocumented, and only the live suite checks Apple still honors it.

### What a policy hears about a command

`shell` and `exec_command` tell a policy which paths outside the workspace a command names (#737).

| Command | Report |
|---|---|
| `cat ~/.zshrc`, `cat ../x`, `cd ..; cat x`, `cat < ~/.zshrc` | each outside path |
| `python3 -c "..."`, `curl x \| sh`, `cat $F`, `cat list \| xargs cat` | "can't tell" |
| typing into a running process | "can't tell" |
| `go test ./...`, `python3 script.py` | nothing |

The last row is why this report isn't a boundary. A test can open any file the sandbox lets it read.
Put a file that must stay closed in `DenyRead`.

## Item 11: Read a non-zero exit as a result, and a timeout as an error

| Outcome | Result |
|---|---|
| non-zero exit | a normal result with `exit_code` set: the build failed, the tool didn't |
| timeout | a tool error; the whole process group is killed |
| output over `InlineOutput` | cut from the middle; the result counts missing bytes |

| Limit | Default | Caps |
|---|---|---|
| `Config.Timeout` | `DefaultTimeout`, 2 minutes | one command |
| `Config.MaxOutput` | `DefaultMaxOutput`, 1 MiB a stream | memory per stream |
| `Config.InlineOutput` | `DefaultInlineOutput`, 32 KiB a stream | what the result carries |
| `InlineOutput` negative | all of `MaxOutput` | for a host that offloads |

With `InlineOutput` negative, a long `go test` run reaches the offload store whole, and the model greps it with `read_tool_result`. Timed-out runs keep the short view.

## Wiring it into a host

```go
package main

import (
	"log"
	"os"

	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/host"
)

func run(cfg *host.Config, roots []string, commands []exec.CommandSpec) error {
	ext, err := exec.New(exec.Config{Roots: roots, Commands: commands})
	if err != nil {
		return err
	}
	app, err := host.NewApp(cfg, os.Stdout, os.Stdin, host.WithExtension(ext))
	if err != nil {
		return err
	}
	defer app.Close()
	return nil
}

func main() {
	cfg, err := host.LoadConfig("agent.json")
	if err != nil {
		log.Fatal(err)
	}
	commands := []exec.CommandSpec{{Name: "test", Argv: []string{"go", "test", "./..."}, ReadOnly: true}}
	if err := run(cfg, []string{"/work/mcpkit"}, commands); err != nil {
		log.Fatal(err)
	}
}
```

The approval prompt shows the command line, directory and confinement, not raw argument JSON.

```
Run test?

  go test ./...
  in /work/mcpkit
  confined by sandbox-exec, no network
```

## Tests

| Command | Runs |
|---|---|
| `go test ./...` | needs nothing installed; commands re-execute the test binary |
| `go test -tags exec_live ./...` | the real sandbox, on macOS |
| `make exec-linux-live` (repo root) | bwrap on Linux, in Docker, as non-root |

**Nothing in CI exercises a real sandbox.** Run both live suites before trusting a backend change.

## Status

Experimental. Open questions: large allowlists, and who may widen one after construction.
