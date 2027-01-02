package exec

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

// Extension contributes the allowlisted command tools, the prompt that tells a
// model how to read their output, and an approval prompt that shows the
// command rather than its JSON arguments.
type Extension struct {
	host.BaseExtension
	src *Source
}

// New builds the extension. It fails when the config has nothing to run,
// when a command cannot be resolved on PATH, or when no sandbox is available and
// Config.Sandbox does not name one; see Config.
func New(cfg Config) (*Extension, error) {
	src, err := NewSource(cfg)
	if err != nil {
		return nil, err
	}
	return &Extension{src: src}, nil
}

// Source is the extension's tool source, for a caller that runs a configured
// command itself with Source.RunCommand.
func (e *Extension) Source() *Source { return e.src }

// Middleware runs Config.Checks after each write. See
// Source.CheckAfterWrite.
func (e *Extension) Middleware() []agent.ToolMiddleware {
	if mw := e.src.CheckAfterWrite(); mw != nil {
		return []agent.ToolMiddleware{mw}
	}
	return nil
}

// Close stops every process the session started with exec_command and the
// network proxy, when Config.Network started one.
func (e *Extension) Close() error { return e.src.Close() }

// SetAnnounce implements host.Announcer. When the network allowlist refuses a
// connection, the refusal is reported in the conversation, so the user can
// see why a command failed.
func (e *Extension) SetAnnounce(fn func(string)) {
	if eg := e.src.egress; eg != nil {
		eg.mu.Lock()
		eg.announce = fn
		eg.mu.Unlock()
	}
}

// SetProcessOutput implements host.ProcessReporter. A process started with
// exec_command streams its output to the surfaces as it prints, up to
// ProcessConfig.StreamBudget per process. The model still reads that output
// through write_stdin.
func (e *Extension) SetProcessOutput(fn func(host.ProcessOutput)) { e.src.setProcessOutput(fn) }

// ResizeProcess implements host.ProcessController. It resizes a tty
// process's terminal, and the process gets SIGWINCH as it would in a real
// terminal. Later ProcessOutput events report the new size.
func (e *Extension) ResizeProcess(id string, cols, rows int) error {
	p, err := e.procOf(id)
	if err != nil {
		return err
	}
	return p.setSize(cols, rows)
}

// WriteProcess implements host.ProcessController. It writes to a running
// process's input, as write_stdin does, but for the user typing in a surface.
// It doesn't wait for or collect output; the model reads that as before.
func (e *Extension) WriteProcess(id, data string) error {
	p, err := e.procOf(id)
	if err != nil {
		return err
	}
	return p.write(data)
}

func (e *Extension) procOf(id string) (*proc, error) {
	if e.src.procs == nil {
		return nil, fmt.Errorf("exec: process tools are off")
	}
	return e.src.procs.get(id)
}

// SetAsk implements host.Asker. With NetworkConfig.Ask set, a connection to an
// unlisted host becomes a question for the user. The question goes through
// the same queue as approvals, and the answer holds for the session.
func (e *Extension) SetAsk(fn func(ctx context.Context, question string) (bool, error)) {
	if eg := e.src.egress; eg != nil {
		eg.mu.Lock()
		eg.asker = fn
		eg.mu.Unlock()
	}
}

// Name identifies the extension. Its tools register under this source id.
func (e *Extension) Name() string { return "exec" }

// Tools returns one tool per allowlisted command, plus "shell" when
// Config.Shell is set.
func (e *Extension) Tools() (agent.ToolSource, error) { return e.src, nil }

// PromptSections states how to read a command's result.
//
// Without being told, a model gets two things wrong. It treats a non-zero exit
// as a broken tool and retries the call instead of reading the failure, and it
// reads a truncated tail as the whole run.
func (e *Extension) PromptSections() []host.PromptSection {
	return []host.PromptSection{host.PromptSectionFunc(func(context.Context) string {
		p := commandsPrompt
		if e.src.shell != nil {
			p = shellPrompt
		}
		if e.src.inline < 0 {
			return p + storedPrompt
		}
		return p
	})}
}

// storedPrompt is added when results come back whole for the host to offload.
// The stub's preview is the head of the run, and the failure is rarely there.
const storedPrompt = `

A long result may come back stored, as a stub with a short preview. The preview
is only the start of the run. To find a failure, call read_tool_result with a
pattern such as "--- FAIL|panic:" and context, rather than reasoning from the
preview.`

const commandsPrompt = `## Running commands

The commands you can run are fixed. Each is its own tool and there is no way to
compose a new one, so if what you need is not there, say so rather than trying
to reach it through the arguments of something that is.

A non-zero exit is a result, not a failure of the tool. Read the output and act
on what it says. Running the same command again unchanged will produce the same
exit code.

Output is capped, and a capped result says how many bytes were dropped from the
middle. When you see that line, the run you are looking at is incomplete: narrow
the command with arguments if it takes them, rather than concluding from a tail.`

const shellPrompt = `## Running commands

Run commands with the shell tool, passing an argv. They run inside a sandbox
that can write only inside the workspace and a few caches, without network
unless configured. Rules decide per command whether it runs straight away, asks
the user, or is refused; a refusal is final, so don't rephrase the command to
get around it.

If a command fails because the sandbox blocked it, the result says so. Escalate
only then, or when you know the command needs the network or paths outside the
workspace, and give a justification the user can judge in one sentence.

A non-zero exit is a result, not a failure of the tool. Read the output and act
on what it says. Running the same command again unchanged will produce the same
exit code.

Output is capped, and a capped result says how many bytes were dropped from the
middle. When you see that line, the run you are looking at is incomplete:
narrow the command rather than concluding from a tail.`

// ApprovalClassifiers judge each shell call by the prefix rules. The
// allowlisted run_* tools keep their per-tool annotations.
func (e *Extension) ApprovalClassifiers() []host.ApprovalClassifier {
	return []host.ApprovalClassifier{e.src.classifyShell, e.src.classifyProcs}
}

// ApprovalRenderers show the command line a user is being asked to approve.
//
// The default renders the call's JSON trimmed to 200 characters. For these
// tools that shows an argument list without its command. A user can't answer
// "do you want to run this" without the argv, the directory, and whether
// anything confines the command.
func (e *Extension) ApprovalRenderers() []host.ApprovalRenderer {
	return []host.ApprovalRenderer{e.renderApproval}
}

func (e *Extension) renderApproval(_ context.Context, info agent.ToolCallInfo) (string, bool) {
	if info.Call.Name == ShellTool {
		return e.src.renderShellApproval(info)
	}
	if q, ok := e.src.renderProcApproval(info); ok {
		return q, true
	}
	c, ok := e.src.cmds[info.Call.Name]
	if !ok {
		return "", false
	}
	argv := append([]string{}, c.spec.Argv...)
	if raw := info.Call.Args.Raw(); len(raw) > 0 {
		var parsed struct {
			Args []string `json:"args"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			// With unparseable arguments the generic rendering is the honest
			// one. It shows the raw text instead of a command line assembled
			// from a guess.
			return "", false
		}
		argv = append(argv, parsed.Args...)
	}

	confinement := e.src.sandbox.Name()
	if !c.spec.AllowNetwork {
		confinement += ", no network"
	} else {
		confinement += ", network allowed"
	}
	return fmt.Sprintf("Run %s?\n\n  %s\n  in %s\n  confined by %s",
		c.spec.Name, strings.Join(argv, " "), c.dir, confinement), true
}

var _ host.Extension = (*Extension)(nil)
