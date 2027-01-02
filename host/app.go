package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	agent "github.com/panyam/chakra"

	"github.com/panyam/chakra/memory"
	"github.com/panyam/chakra/provider"
	gocurrent "github.com/panyam/gocurrent"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
	agentsclient "github.com/panyam/mcpkit/experimental/ext/agents/clients/go"
)

// App is agentchat's testable core: everything the binary does minus flag
// parsing and signal handling. Construct with NewApp, converse with RunTurn
// (one input, one rendered turn) or REPL (interactive loop).
type App struct {
	cfg    *Config
	runner *agent.Runner

	// team drives the conversation as a handoff Team (Config.Team) instead of
	// the single runner. activeTeamAgent is the persisted active member, so the
	// member that received control still has it on the next user turn. Both are
	// zero in single-agent mode. Guarded by turnMu.
	team            *agent.Team
	activeTeamAgent string

	// teamPersist says the running team turn persists its members' events.
	// The Team forwards each event tagged, and HostSubAgentEvent renders the
	// attribution. With teamPersist set, the RunStore also gets the member's
	// flat runner event. It is set for the duration of a team turn that has a
	// RunStore.
	teamPersist atomic.Bool

	// framing says a turn that persists is running. While it is set, emit
	// marks the events that frame the turn (its input, steers, and how it
	// ended) for the RunStore.
	framing atomic.Bool

	sources *agent.MultiSource
	// searchableSources holds the source ids Config.ToolSearch covers. It is
	// set once, before any server connects.
	searchableSources map[string]bool

	// audit stores each call's policy decision. It is nil without a policy.
	audit *auditor

	owners   toolOwners
	history  []agent.Message
	replOut  io.Writer // terminal REPL draws its own prompt here
	failover *provider.Failover

	// servers holds the connected MCP servers. It has the Group that owns their
	// connection lifecycle, the clients, the persona-visible tool mirror, and
	// the oauth token sources. See docs/SERVER_STATE.md and serverSet.
	servers serverSet

	// streams holds the inbound event plumbing for those servers. It has the
	// live subscriptions, the fan-in that merges them, and the context that
	// bounds them. Only populated when the async control plane is on. See
	// streamSet.
	streams streamSet

	// agentPool backs the runner-control meta-tools (Config.RunnerControl,
	// issue 1166). It holds the registry of spawnable personas and their live
	// handles. Nil when runner control is off.
	agentPool *agent.AgentPool

	// tp is the tracer provider, held so the ready-observer can load a late
	// server's skills with the same instrumentation as the boot path.
	tp core.TracerProvider

	// log is the operational slog logger (WithLogger; discards by default),
	// held for construction-time and lifecycle warnings.
	log *slog.Logger

	// Skills load in the ready-observer, for late servers too. So their prompt
	// blocks and load_skill catalog are shared mutable state. Two readers read
	// that state live, the dynamic system prompt (buildInstructions ->
	// RunnerConfig.InstructionsFunc) and the load_skill tool. serverOrder keeps
	// assembly deterministic.
	skills *skillSet

	// watchCtx bounds the host's subscriptions/listen streams for list_changed
	// on the stateless wire, and Close ends them.
	watchCtx  context.Context
	watchStop context.CancelFunc

	triggers *agent.TriggerPolicy
	approval *agent.TieredApproval
	// policy runs before approval, and calls it. Nil without WithPolicy or
	// approval.outside.
	policy *agent.PolicyGate
	// screen checks each user message before the turn runs (#83). Nil when
	// screening.hidden is off and no judge is set.
	screen *agent.ScreenChain
	// taint backs approval.taintGate (#531). Nil when the gate is off.
	taint *agent.Taint

	tasks  *taskSet
	events *eventSpine
	// metaTools offers the model the control-plane tools, and only
	// Config.MetaTools sets it. eventPlane subscribes servers' event
	// streams, and triggers or configured events set it too (#383).
	metaTools  bool
	eventPlane bool
	turnMu     sync.Mutex
	// acceptMu makes Accept calls take turns, so a second Accept sees the
	// turn the first one started and steers into it.
	acceptMu sync.Mutex
	// turnWaitServers is Config.TurnWaitServersSec. Zero means NewApp
	// already waited for the first connect round.
	turnWaitServers time.Duration

	// toolCtl stops the running turn's tool calls (InterruptCalls). It has
	// its own mutex because RunTurn holds turnMu for the whole turn. The turn
	// installs its channel and clears it at the end. A send with no turn
	// running would otherwise sit in the buffer and stop the next turn's first
	// call, as agent.TurnRequest.Control warns.
	toolCtl toolControl

	// session is the persistence seam (WithRunStore). It holds the store, the
	// /sessions paging position, and the active run. Each turn appends to the
	// active run. sessionState explains why its locking is deliberately not
	// uniform.
	session sessionState

	// blobs returns the active run's blobs, and blobRefs says whether events
	// may refer to them. runBlobs sets both.
	blobs    func(context.Context) agent.RunBlobs
	blobRefs bool

	// memory is the working-memory source when Config.Memory is set; nil
	// when memory is off. Held so RunTurn can inject its summary and the
	// /memory command can list it.
	memory *memory.Source

	// connections and providerSwitch form the runtime provider-switch seam
	// (Config.Connections). The Runner holds the switch, and /provider swaps
	// the provider under it. Both are nil when Connections is not configured.
	connections    *connectionRegistry
	providerSwitch *providerSwitch
	// connectionTools are the extensions whose tools depend on the
	// connection. Written only while NewApp applies extensions.
	connectionTools []connectionTools

	// listWatch routes each server's list_changed notifications (agents,
	// events) to the state discovery built for it. See listWatchers.
	listWatch listWatchers

	// extensions are the registered Extensions, retained past construction
	// so per-turn lifecycle (TurnStart) can reach them.
	extensions []Extension

	// approvalRenderers are collected from the extensions in registration
	// order and consulted before the built-in prompt format.
	approvalRenderers []ApprovalRenderer
	// grants are the skill allowed-tools grants approved this session and
	// active this turn (#187).
	grants           skillGrants
	approvalChoosers []ApprovalChooser
	// approvalClassifiers, also in registration order; see classifyApproval.
	approvalClassifiers []ApprovalClassifier

	// skillDirs are the local skill folders, labels filled in.
	skillDirs []SkillDir

	// roots answers roots/list; nil when the host declares no roots, which
	// also leaves the roots capability unadvertised.
	roots *rootSet

	// steer queues input sent while a turn runs; see Submit.
	steer steerQueue

	// turns holds the running turn's id; see CancelTurn.
	turns turnControl
	// inbox holds messages from other sessions; see DeliverMessage.
	inbox inbox

	// asks counts the questions nobody has answered yet; see Activity.
	asks atomic.Int32

	// sent remembers the client message ids Submit ran; see Submit.
	sent sentMessages

	// confirm puts a yes/no question to the user through the same queue as
	// approval asks and elicitations; sampling uses it, and Asker extensions
	// get it.
	confirm func(ctx context.Context, message string) (bool, error)

	// chatProvider is the session's model, as the Runner sees it.
	chatProvider agent.Provider

	// sampling totals what servers' sampling requests have cost this session.
	sampling samplingState

	// stepStages are the extensions' before-each-model-call stages, in
	// registration order, appended after the host's own.
	stepStages []agent.StepStage

	// turnEndHooks are the extensions' turn-end hooks, in registration order.
	// The main Runner runs them; sub-agents don't.
	turnEndHooks []agent.TurnEndHook

	// replyChecks are the extensions' reply checks, in registration order.
	// The main Runner runs them; sub-agents don't.
	replyChecks []agent.ReplyCheck

	// toolOrigins records what each source id IS, so spotlight provenance comes
	// from a tool's origin rather than from config. An origin is recorded where
	// its source is added. Later, a server id and an extension name are both
	// arbitrary strings, and anything that reads them back can't tell them
	// apart.
	toolOrigins map[string]agent.Provenance
	// originsMu guards toolOrigins. Servers that become ready together
	// record their origins from separate Group goroutines.
	originsMu sync.RWMutex

	// commands is the slash-command registry every surface dispatches
	// through (Dispatch / Commands). Built in NewApp.
	commands *CommandRegistry

	// compactLimits holds each connection's compaction limit, and compactor
	// reads the active one's before every model call.
	compactLimits *compactLimits
	compactor     *liveCompactor

	// switchMu makes one change of the model, the approval mode or the
	// compaction limit whole: the old value, the new one and the saved one
	// (switchProvider, switchApproval, switchCompactAt).
	switchMu sync.Mutex
	// updateMu orders HostSessionUpdated events (announceUpdate).
	updateMu sync.Mutex

	// promptBuilder assembles the per-turn system prompt from ordered sections
	// (base instructions + per-server skills by default; customizable via
	// WithSystemPromptBuilder). Wired as RunnerConfig.InstructionsFunc.
	promptBuilder *SystemPromptBuilder

	// context is the declared pre-turn context-assembly pipeline (#1026).
	context contextPipeline

	// overlay persists mutable config picks (active connection, approval
	// mode, compaction limit) back to a local-overlay file when WithConfigOverlay is set; nil
	// means runtime changes are session-only.
	overlay *configOverlay
}

// AppOption customizes construction. The provider override exists so tests
// and offline demos can run the full app on a scripted StubProvider.
type AppOption func(*appOptions)

type appOptions struct {
	inbox           InboxConfig
	skillDirs       []SkillDir
	roots           []string
	limitRoots      bool
	allowedRoots    []string
	provider        agent.Provider
	ui              agent.ElicitationUI
	tp              core.TracerProvider
	mp              core.MeterProvider
	logger          *slog.Logger
	store           agent.RunStore
	memoryStore     agent.MemoryStore
	providerBuilder ProviderBuilder
	connectionTypes ConnectionTypes
	observers       []Observer
	configPath      string
	promptMutate    func(*SystemPromptBuilder)
	browserOpener   func(string) error
	extensions      []Extension
	serverTokens    func(serverID string) core.TokenSource
	toolSources     []namedToolSource
	stepStages      []agent.StepStage
	policy          *PolicyConfig
}

// WithStepStages adds step stages to the main agent's Runner (#658). They run
// before every model call, after the host's own stages and after the
// extensions' stages, ordered by scope as agent.StepStage describes. Sub-agents
// don't run them. Calling the option more than once adds more stages.
//
// Use it for a stage that needs no extension around it. Say a small model
// calls a current-date tool five times in a row. Each result holds a new
// timestamp, so the default stuck key sees five different steps. A detector
// whose key blanks the timestamp catches the repeat:
//
//	host.WithStepStages(agent.NewStuckDetector(agent.StuckConfig{
//		Key:    blankTimestamps,
//		Policy: agent.CollapseStuckSteps(blankTimestamps),
//	}))
//
// See docs/HOOKS.md, "Before each model call".
func WithStepStages(stages ...agent.StepStage) AppOption {
	return func(o *appOptions) { o.stepStages = append(o.stepStages, stages...) }
}

// namedToolSource is one WithToolSource call.
type namedToolSource struct {
	id  string
	src agent.ToolSource
}

// WithToolSource adds a Go tool source, such as an agent.FuncSource, beside
// the App's MCP servers (#657). A program with a few built-in tools, such as
// the current date, can offer them without running an MCP server for them.
//
// The source joins the App's tools under id, as a server does. A name that
// collides with another source's is offered in the qualified "id/name" form,
// /tools lists the source's tools, and ServerTools(ctx, id) returns them.
// Sub-agents, fan-out members and a team see them too, since those get the
// servers' tools. The host records no provenance for the source, so spotlight
// treats its output as world unless Config.Spotlight labels its tools.
//
// id must be non-empty, must not contain "/", and must differ from every
// server id, skill folder label, extension name and other source id. NewApp
// fails otherwise. Calling the option more than once adds more sources.
func WithToolSource(id string, src agent.ToolSource) AppOption {
	return func(o *appOptions) { o.toolSources = append(o.toolSources, namedToolSource{id: id, src: src}) }
}

// WithBrowserOpener overrides how the interactive (oauth) auth type opens the
// authorization URL. Nil (the default) uses the platform browser. A headless or
// kiosk deployment injects its own launcher; a test injects a scripted
// redirect-follower so the authorization-code flow runs without a real browser.
func WithBrowserOpener(fn func(string) error) AppOption {
	return func(o *appOptions) { o.browserOpener = fn }
}

// WithSystemPromptBuilder customizes per-turn system-prompt assembly. The
// mutator receives the default builder (base instructions, then per-server skill
// blocks) after it is assembled in NewApp, so a caller can reorder sections,
// insert profile/domain-guide sections, or replace Sections wholesale. It runs
// once at construction; the resulting builder's Build runs each turn.
func WithSystemPromptBuilder(mutate func(*SystemPromptBuilder)) AppOption {
	return func(o *appOptions) { o.promptMutate = mutate }
}

// WithProvider overrides the OpenAI-compatible provider built from config.
func WithProvider(p agent.Provider) AppOption {
	return func(o *appOptions) { o.provider = p }
}

// WithElicitationUI overrides the terminal elicitation UI (tests script it).
func WithElicitationUI(ui agent.ElicitationUI) AppOption {
	return func(o *appOptions) { o.ui = ui }
}

// WithTracerProvider opts every layer into SEP 414 spans: agent turn/step/
// tool spans, client dispatch spans (stitched as children), and skills
// activation spans. Nil means noop.
func WithTracerProvider(tp core.TracerProvider) AppOption {
	return func(o *appOptions) { o.tp = tp }
}

// WithMeterProvider opts the agent Runner and its sub-agents into OTel metric
// emission (issue 1023). The Runner then emits the per-turn and per-tool-call
// instruments behind the mcpkit-agent Grafana dashboard. Pair it with
// WithTracerProvider on the same OTLP endpoint, so traces and metrics reach
// one collector. Nil means noop.
func WithMeterProvider(mp core.MeterProvider) AppOption {
	return func(o *appOptions) { o.mp = mp }
}

// WithLogger sets the operational slog logger (failover transitions, future
// policy events). The transcript renderer is UI, not logging, and never
// routes here. Nil discards.
func WithLogger(l *slog.Logger) AppOption {
	return func(o *appOptions) { o.logger = l }
}

// WithConfigOverlay enables runtime-config persistence. Slash commands change
// two mutable picks, the /provider active connection and the /approve mode.
// The host writes those picks to the local-overlay file beside configPath
// (kitchen-sink.json -> kitchen-sink.local.json). They survive a restart once
// the launcher loads the config with LoadConfigWithOverlay. configPath is the
// base config path, not the overlay path. Without this option the picks are
// session-only. A persist failure degrades to a warning and never fails the
// command. The RunStore persistence contract works the same way.
func WithConfigOverlay(configPath string) AppOption {
	return func(o *appOptions) { o.configPath = configPath }
}

// addToolSources registers the WithToolSource sources in the aggregate and in
// the persona view. It runs before any server connects, so a source's id
// can't race a server's registration.
func (a *App) addToolSources(srcs []namedToolSource) error {
	taken := map[string]string{}
	for _, sc := range a.cfg.Servers {
		taken[sc.ID] = "server"
	}
	for _, d := range a.skillDirs {
		taken[d.Label] = "skill folder"
	}
	for _, ns := range srcs {
		if ns.id == "" {
			return fmt.Errorf("host: tool source has no id")
		}
		if what, ok := taken[ns.id]; ok {
			return fmt.Errorf("host: tool source id %q is already a %s", ns.id, what)
		}
		if ns.src == nil {
			return fmt.Errorf("host: tool source %q is nil", ns.id)
		}
		if err := a.sources.Add(ns.id, ns.src); err != nil {
			return fmt.Errorf("host: tool source: %w", err)
		}
		if a.servers.tools != nil {
			if err := a.servers.tools.Add(ns.id, ns.src); err != nil {
				return fmt.Errorf("host: tool source: %w", err)
			}
		}
		taken[ns.id] = "tool source"
	}
	return nil
}

// registerServerTools wraps a now-ready server's client as a ToolSource (with
// its per-server allow filter) and adds it to the aggregate and, when
// sub-agents are configured, the sub-agent view. The connection Group's
// observer calls it on StateReady, possibly for several servers at once. So
// it relies on MultiSource.Add being safe for concurrent use. A registration
// failure degrades to a warning, never a crash.
func (a *App) registerServerTools(sc ServerConfig, c *client.Client) {
	if c == nil {
		return
	}
	opts := []agent.ClientSourceOption{
		agent.WithInputHandler(client.DefaultInputHandler(c)),
		agent.WithTaskStatusHook(func(dt *core.DetailedTask) { a.emit(HostEvent{Kind: HostTaskStatus, TaskStatus: dt}) }),
		agent.WithTaskGrace(a.cfg.taskGrace()),
		agent.WithTaskDetachHook(a.onTaskDetach),
		agent.WithTaskCompletionHook(func(bt *client.BackgroundTask) { a.onTaskComplete(sc.ID, bt) }),
		agent.WithResourceTools(notSkillFile),
	}
	if a.roots != nil {
		opts = append(opts, agent.WithFileInputs(a.roots.resolve))
	}
	var src agent.ToolSource = agent.NewClientSource(c, opts...)
	if sc.CallTimeoutSec > 0 {
		src = &timeoutSource{inner: src, d: callTimeout(sc), serverID: sc.ID}
	}
	src = newListCheck(src, sc, func(msg string) { a.emit(HostEvent{Kind: HostSessionWarn, Err: msg}) })
	if len(sc.Allow) > 0 && !slices.Equal(sc.Allow, []string{allowAll}) {
		allowed := make(map[string]bool, len(sc.Allow))
		for _, name := range sc.Allow {
			allowed[name] = true
		}
		src = agent.NewFilterSource(src, func(d core.ToolDef) bool { return allowed[d.Name] })
	}
	if len(sc.Deny) > 0 {
		denied := make(map[string]bool, len(sc.Deny))
		for _, name := range sc.Deny {
			denied[name] = true
		}
		src = agent.NewFilterSource(src, func(d core.ToolDef) bool { return !denied[d.Name] })
	}
	if sc.ToolPrefix != "" {
		src = &prefixSource{inner: src, prefix: sc.ToolPrefix}
	}
	// Outermost: map an unreachable-server transport error on any call to a
	// non-fatal ErrNotAvailableNow miss (docs/SERVER_STATE.md).
	src = newAvailabilitySource(src, sc.ID)
	a.recordOrigin(sc.ID, agent.ProvenanceServer)
	if err := a.sources.Add(sc.ID, src); err != nil {
		a.emit(HostEvent{Kind: HostSessionWarn, Err: fmt.Sprintf("register tools for %s: %v", sc.ID, err)})
		return
	}
	if a.servers.tools != nil {
		_ = a.servers.tools.Add(sc.ID, src)
	}
	// A late-added source changes the tool list; clear any cached aggregate so
	// the next turn sees the new tools.
	a.sources.Invalidate()
}

// notSkillFile keeps skill:// files out of read_resource and list_resources.
// A model reaches a skill through load_skill, which asks for approval first
// (SEP-2640), so read_resource must not offer a way around it.
func notSkillFile(uri string) bool { return !strings.HasPrefix(uri, "skill://") }

// errString renders an error for a HostEvent's Err field, empty for nil.
func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// NewApp connects every configured server and assembles the agent. The
// returned App owns the client connections; call Close when done.
func NewApp(cfg *Config, out io.Writer, in io.Reader, opts ...AppOption) (*App, error) {
	if err := validateTeamExclusive(cfg); err != nil {
		return nil, err
	}
	if cfg.Stuck != nil {
		if _, err := cfg.Stuck.policy(); err != nil {
			return nil, err
		}
	}
	var o appOptions
	for _, opt := range opts {
		opt(&o)
	}
	if o.tp == nil {
		o.tp = core.NoopTracerProvider{}
	}
	if o.mp == nil {
		o.mp = core.NoopMeterProvider{}
	}
	if o.logger == nil {
		o.logger = slog.New(slog.DiscardHandler)
	}
	// A nil writer is a valid "discard output" request: the default renderer and
	// the terminal elicitation UI both write to it, and servers now emit
	// state-change events during construction, so a nil here would panic.
	if out == nil {
		out = io.Discard
	}

	observers := o.observers
	if len(observers) == 0 {
		observers = []Observer{newRenderer(out, envColorEnabled())}
	}
	elicUI := o.ui
	if elicUI == nil {
		elicUI = terminalElicitationUI(bufio.NewReader(in), out)
	}

	multi := agent.NewMultiSource()
	app := &App{cfg: cfg, sources: multi, events: &eventSpine{observers: observers}, replOut: out, tasks: newTaskSet(), skills: newSkillSet(), session: sessionState{store: o.store},
		streams: streamSet{subs: map[string]*subscription{}},
		servers: serverSet{oauth: map[string]loginSource{}},
		tp:      o.tp, log: o.logger}
	app.blobs, app.blobRefs = app.runBlobs()
	// Bring the retained event log up before anything can emit (the
	// server-connect hooks below capture app and fire asynchronously).
	// MaxEventLogRetention 0 keeps the unbounded log, and a positive value caps
	// the retained window. NewBoundedQueue evicts the oldest events. Offsets are
	// still absolute, so Subscribe's deep replay still stitches.
	if cfg.MaxEventLogRetention > 0 {
		app.events.log = gocurrent.NewBoundedQueue[HostEvent](cfg.MaxEventLogRetention)
	} else {
		app.events.log = gocurrent.NewQueue[HostEvent]()
	}
	// Elicitations broadcast to every surface via the event log and resolve on
	// the first responder; the local UI is one responder (barrierElicit).
	coord := agent.NewElicitationCoordinator(app.barrierElicit(elicUI))
	for _, sc := range cfg.Servers {
		app.skills.track(sc.ID)
	}
	// Local skill folders come after the servers in the prompt and catalog.
	app.skillDirs = resolveSkillDirs(append(append([]SkillDir(nil), cfg.SkillDirs...), o.skillDirs...))
	for _, d := range app.skillDirs {
		for _, sc := range cfg.Servers {
			if sc.ID == d.Label {
				return nil, fmt.Errorf("host: skill folder %s has label %q, which a server already uses", d.Path, d.Label)
			}
		}
		app.skills.track(d.Label)
	}
	if dirs := append(append([]string(nil), cfg.Roots...), o.roots...); len(dirs) > 0 {
		roots, err := resolveRoots(dirs)
		if err != nil {
			return nil, err
		}
		app.roots = &rootSet{roots: roots, limited: o.limitRoots, allowed: o.allowedRoots}
	}
	if o.configPath != "" {
		app.overlay = &configOverlay{path: overlayPathFor(o.configPath)}
	}
	// The approval "ask" prompt uses the same FIFO seam as elicitation, so a
	// gated tool call never stacks a dialog against a concurrent elicitation.
	ask := func(ctx context.Context, info agent.ToolCallInfo) (bool, error) {
		ok, err := coord.Confirm(withAskedCall(ctx, info), app.renderApproval(ctx, info))
		if ok && err == nil {
			app.noteApprovedSkillLoad(info)
		}
		return ok, err
	}
	app.confirm = coord.Confirm
	choose := func(ctx context.Context, info agent.ToolCallInfo) (agent.Choice, error) {
		return app.chooseApproval(withAskedCall(ctx, info), info, agent.ElicitationUI(coord.Handler()))
	}
	classify := app.classifyApproval
	if cfg.Approval != nil && cfg.Approval.TaintGate {
		// Extension classifiers go first. They know a tool's arguments, and
		// the taint then skips a call one of them ruled read-only.
		app.taint = agent.NewTaint(agent.TaintConfig{Classify: app.classifyTool(cfg.Spotlight.labels())})
		classify = agent.CombineClassifiers(app.classifyApproval, app.taint.Classify)
	}
	policyAsk := agent.WithPolicyAsk(app.askPolicy(agent.ElicitationUI(coord.Handler())))
	app.approval = cfg.Approval.buildApproval(ask, choose, app.rememberKey, classify, app.grantCovers, policyAsk)
	policy, err := policyConfig(cfg, o.policy)
	if err != nil {
		return nil, err
	}
	if policy != nil {
		approval := app.approval
		if approval == nil {
			approval = (&ApprovalConfig{Mode: "allow"}).buildApproval(ask, choose, app.rememberKey, classify, app.grantCovers, policyAsk)
		}
		app.audit = &auditor{app: app, principal: policy.Principal, actingAs: policy.ActingAs}
		if app.policy, err = app.buildPolicyGate(policy, approval, cfg.Spotlight.labels()); err != nil {
			return nil, err
		}
	}

	// serverTools mirrors only the server sources, with no meta-tools and no
	// sub-agents. A sub-agent or fan-out persona gets this filtered view of the
	// servers. It can't see the meta-tools or the other personas, so it can't
	// recurse. Built only when personas are configured.
	if len(cfg.SubAgents) > 0 || len(cfg.FanOut) > 0 || cfg.Team != nil {
		app.servers.tools = agent.NewMultiSource()
	}
	if err := app.addToolSources(o.toolSources); err != nil {
		return nil, err
	}

	var toolSearch *agent.ToolSearch
	if cfg.ToolSearch != nil {
		if err := cfg.ToolSearch.validate(cfg); err != nil {
			return nil, fmt.Errorf("host: %w", err)
		}
		app.searchableSources = map[string]bool{}
		for _, sc := range cfg.Servers {
			app.searchableSources[sc.ID] = true
		}
		for _, ns := range o.toolSources {
			app.searchableSources[ns.id] = true
		}
		if toolSearch, err = app.buildToolSearch(cfg.ToolSearch); err != nil {
			return nil, err
		}
	}

	// Build one client per server and hand it to the connection Group, which
	// connects them asynchronously and calls the observer as each transitions.
	// A server's tools register the moment it becomes ready (registerServerTools).
	// So a server can be down at boot or come up late, and it still wires its
	// tools in without blocking or failing the agent. Required servers block
	// boot below.
	serverByID := make(map[string]ServerConfig, len(cfg.Servers))
	clientByID := make(map[string]*client.Client, len(cfg.Servers))
	onState := func(ch client.StateChange) {
		app.emit(HostEvent{Kind: HostServerStateChanged, ServerID: ch.ID, ServerState: ch.State.String(), Err: errString(ch.Err)})
		if ch.State == client.StateReady {
			app.registerServerTools(serverByID[ch.ID], clientByID[ch.ID])
			// On the session wire WithToolsListChangedHandler covers this; the
			// stateless wire delivers tools/list_changed only on a listen
			// stream (#112).
			app.watchListChanged(ch.ID, clientByID[ch.ID], core.SubscriptionFilterToolsListChanged, "notifications/tools/list_changed", "tools", multi.Invalidate)
			app.onServerSkills(serverByID[ch.ID], clientByID[ch.ID])
			// Instructions are independent of skills (a server can send them with
			// skills off), so record them separately, before onServerSkills'
			// skills opt-out can return early.
			app.recordServerInstructions(serverByID[ch.ID], clientByID[ch.ID])
			app.onServerEvents(serverByID[ch.ID])
		}
	}
	groupOpts := []client.GroupOption{client.WithObserver(onState)}
	if d, ok := cfg.requiredTimeout(); ok {
		groupOpts = append(groupOpts, client.WithRequiredTimeout(d))
	}
	app.servers.group = client.NewGroup(groupOpts...)
	for _, sc := range cfg.Servers {
		headers, missing := resolveRefs(sc.Headers, os.Getenv)
		what := "header"
		env, missingEnv := resolveRefs(sc.Env, os.Getenv)
		if missing == "" && missingEnv != "" {
			missing, what = missingEnv, "env"
		}
		if missing != "" {
			msg := fmt.Sprintf("server %s: %s needs $%s, which is unset or empty", sc.ID, what, missing)
			if sc.Required {
				app.Close()
				return nil, fmt.Errorf("agentchat: %s", msg)
			}
			app.emit(HostEvent{Kind: HostSessionWarn, Err: msg + "; skipping the server"})
			continue
		}
		copts := []client.ClientOption{
			client.WithGetSSEStream(),
			client.WithTasksExtension(),
			client.WithElicitationHandler(coord.Handler()),
			client.WithToolsListChangedHandler(multi.Invalidate),
			client.WithNotificationCallback(app.listWatch.notify(sc.ID)),
			client.WithTracerProvider(o.tp),
		}
		if app.roots != nil {
			copts = append(copts, client.WithRootsHandler(app.roots.list), client.WithFileInputs())
		}
		if cfg.Sampling != nil && cfg.Sampling.Enabled {
			copts = append(copts, client.WithSamplingHandler(app.samplingHandler(sc.ID)))
		}
		if mode, ok := client.ParseClientMode(sc.Wire); ok {
			copts = append(copts, client.WithClientMode(mode))
		}
		if sc.Command != "" {
			// The resolved values go to the child only. serverByID keeps the
			// config as written, so no secret reaches a listing or an event.
			run := sc
			run.Env = env
			copts = append(copts, commandOptions(run, o.logger)...)
		}
		if headers != nil {
			copts = append(copts, headerOption(headers))
		}
		authOpt, loginSrc, err := authOption(sc, o.browserOpener)
		if err != nil {
			app.Close()
			return nil, err
		}
		if ts := o.serverToken(sc.ID); ts != nil {
			authOpt, loginSrc = client.WithTokenSource(ts), nil
		}
		if authOpt != nil {
			copts = append(copts, authOpt)
		}
		if loginSrc != nil {
			app.servers.oauth[sc.ID] = loginSrc
		}
		// A server refuses agents/list from a client that didn't declare the
		// extension (mcpkit#1673), so declare it wherever discovery may run.
		if sc.Agents == nil || *sc.Agents {
			copts = append(copts, agentsclient.WithExtension())
		}
		c := client.NewClient(sc.URL, core.ClientInfo{Name: "agentchat", Version: "0.1"}, copts...)
		app.servers.clients = append(app.servers.clients, c)
		serverByID[sc.ID] = sc
		clientByID[sc.ID] = c
		app.servers.group.Add(sc.ID, c, sc.Required)
	}
	// The event infrastructure (fanIn + subscription ctx) must exist before the
	// servers connect, so the ready-observer can subscribe a server's event
	// streams the moment it connects — late servers included. The consumer
	// goroutine starts later, once the Runner exists; streams buffer until then.
	app.metaTools = cfg.MetaTools
	app.eventPlane = cfg.MetaTools || len(cfg.Triggers) > 0
	for _, sc := range cfg.Servers {
		app.eventPlane = app.eventPlane || len(sc.Events) > 0
	}
	app.watchCtx, app.watchStop = context.WithCancel(context.Background())
	// Before the group starts: a server that is ready at once installs its
	// event hints from the ready-observer, which needs the policy to exist.
	app.inbox.events = agent.NewEventInjectionPolicy(agent.EventInjectionConfig{Hints: hintOverrides(cfg)})
	app.inbox.source = app.eventSource(cfg.Spotlight.labels())
	// The fan-in always exists, because App.Deliver feeds it even when no
	// server has events configured.
	app.streams.ctx, app.streams.stop = context.WithCancel(context.Background())
	app.streams.fanIn = gocurrent.NewFanIn[agent.IncomingEvent]()
	app.streams.local = make(chan agent.IncomingEvent, 64)
	app.streams.fanIn.Add(app.streams.local)
	app.streams.turns = gocurrent.NewWriter(func(work func()) error { work(); return nil },
		gocurrent.WithInputBuffer[func()](16))

	app.servers.group.Start(context.Background())
	// Block only for the servers marked required; the rest keep connecting in
	// the background and register via the observer as they become ready.
	if err := app.servers.group.WaitRequired(context.Background()); err != nil {
		app.Close()
		return nil, fmt.Errorf("agentchat: %w", err)
	}
	// Wait for the initial connect round to settle (bounded) so reachable
	// servers are ready and their tools + skills registered before the first
	// turn. A down server fails fast and does not block, and a slow one wires
	// in later via the observer. The ready-observer (onServerSkills) loads
	// skills, both eager blocks and the load_skill catalog, into shared state.
	// The dynamic system prompt (buildInstructions) and load_skill read that
	// state live. So a server that connects after boot contributes its skills
	// on the next turn.
	if cfg.TurnWaitServersSec > 0 {
		app.turnWaitServers = time.Duration(cfg.TurnWaitServersSec) * time.Second
	} else {
		_ = app.servers.group.WaitSettled(context.Background())
	}
	app.loadLocalSkills()

	prov := o.provider
	if prov == nil && cfg.Connections != nil {
		build := o.providerBuilder
		if build == nil {
			build = func(conn ConnectionConfig) (agent.Provider, error) {
				return buildProvider(conn, func(reason string) {
					app.emit(HostEvent{Kind: HostSessionWarn, Err: "model connection sent full history: " + reason})
				}, o.connectionTypes)
			}
		}
		reg, err := newConnectionRegistry(cfg.Connections, build)
		if err != nil {
			app.Close()
			return nil, err
		}
		active, err := reg.ActiveProvider()
		if err != nil {
			app.Close()
			return nil, err
		}
		app.connections = reg
		app.providerSwitch = newProviderSwitch(active)
		prov = app.providerSwitch
	}
	if prov == nil {
		var err error
		prov, err = provider.NewOpenAI(provider.OpenAIConfig{
			BaseURL: cfg.Model.BaseURL,
			Model:   cfg.Model.Model,
			APIKey:  cfg.APIKey(),
		})
		if err != nil {
			app.Close()
			return nil, err
		}
	}
	if b := cfg.Model.Backup; b != nil {
		backup, err := provider.NewOpenAI(provider.OpenAIConfig{
			BaseURL: b.BaseURL,
			Model:   b.Model,
			APIKey:  os.Getenv(b.APIKeyEnv),
		})
		if err != nil {
			app.Close()
			return nil, fmt.Errorf("agentchat: backup model: %w", err)
		}
		fo, err := provider.NewFailover(provider.FailoverConfig{
			Primary: prov,
			Backup:  backup,
			Logger:  o.logger,
		})
		if err != nil {
			app.Close()
			return nil, err
		}
		prov = fo
		app.failover = fo
	}

	app.triggers = agent.NewTriggerPolicy(agent.TriggerPolicyConfig{
		Bindings: buildTriggerBindings(cfg.Triggers),
		Logger:   o.logger,
	})

	if app.metaTools {
		if err := app.registerMetaTools(multi); err != nil {
			app.Close()
			return nil, err
		}
	}

	// Working memory is a leaf source added to the aggregate, so its
	// remember/recall/forget tools sit alongside the server tools (and are
	// covered by offloading below like any other source).
	if cfg.Memory != nil {
		if err := app.registerMemory(multi, o.memoryStore); err != nil {
			app.Close()
			return nil, err
		}
	}

	// Sub-agent personas are AgentSources added to the aggregate: the main
	// agent delegates to them as tools. Each runs on the shared provider over
	// a filtered view of serverTools (built above), so it never sees the
	// meta-tools or its sibling personas.
	if len(cfg.SubAgents) > 0 {
		if err := app.registerSubAgents(multi, app.servers.tools, prov, o.tp, o.mp); err != nil {
			app.Close()
			return nil, err
		}
	}

	// Fan-out groups: one tool per group that broadcasts a task to its member
	// personas concurrently (agent.FanOutSource). Members are built like
	// sub-agents (serverTools-only), so the same memory-free rule holds.
	if len(cfg.FanOut) > 0 {
		if err := app.registerFanOut(multi, app.servers.tools, prov, o.tp, o.mp); err != nil {
			app.Close()
			return nil, err
		}
	}

	// Server-advertised agents (experimental/ext/agents, issue 1144): discover
	// each connected server's roster (agents/list) and add a lazy delegate per
	// agent to the main aggregate. Resolution waits for the first delegation.
	// It calls agents/get for the instructions and scoped tools, so scoped
	// schemas never bloat the supervisor's context. Degrades to a warning per
	// server.
	app.registerServerAgents(multi, newAgentModels(prov, app.connections), o.tp, o.mp, cfg.Servers, clientByID)

	// Runner-control meta-tools: let the main model spawn/await/cancel the
	// configured personas in the background with handles (issue 1166). Reuses
	// the persona child Runners; only meaningful with SubAgents.
	if cfg.RunnerControl && len(cfg.SubAgents) > 0 {
		if err := app.registerRunnerControl(multi, app.servers.tools, prov, o.tp, o.mp); err != nil {
			app.Close()
			return nil, err
		}
	}

	// Team mode: a handoff Team drives RunTurn instead of the single runner.
	// Validated mutually exclusive with the single-agent features above.
	if cfg.Team != nil {
		team, err := app.buildTeam(app.servers.tools, prov, o.tp, o.mp)
		if err != nil {
			app.Close()
			return nil, err
		}
		app.team = team
		app.activeTeamAgent = team.StartAgent()
	}

	// Offloading wraps the whole aggregate, so one read_tool_result covers
	// every server's tools. Offloading substitutes a stub,
	// and the stub is a normal ToolResult. So the transcript and persisted
	// log see exactly what the model saw.
	var runnerTools agent.ToolSource = multi
	if cfg.ReadOnlyTools {
		runnerTools = agent.NewFilterSource(multi, offeredReadOnly)
	}
	if cfg.Offload != nil {
		runnerTools = agent.NewOffloadingSource(runnerTools, app.blobs, cfg.Offload.toAgent())
	}

	// The default system prompt is base instructions followed by the connected
	// servers' skill blocks; both are recomputed each turn so a late-connecting
	// server's skills appear without a restart. WithSystemPromptBuilder can
	// reorder or extend it.
	app.promptBuilder = app.defaultPromptBuilder()
	if o.promptMutate != nil {
		o.promptMutate(app.promptBuilder)
	}

	app.inbox.cfg = o.inbox

	// The pre-turn context pipeline, in declared order. Built after the
	// producers exist (the inbox above, memory below) so a nil producer
	// contributes no stage at all rather than a stage that no-ops. See
	// contextPipeline for the order's rationale and where a new stage goes.
	app.context = contextPipeline{
		durable:   []ContextStage{app.inboxAtStart()},
		transient: app.memoryStages(),
	}

	app.chatProvider = prov
	runnerCfg := agent.RunnerConfig{
		Provider:         prov,
		Tools:            runnerTools,
		InstructionsFunc: app.promptBuilder.Build,
		MaxSteps:         cfg.MaxSteps,
		StepStages:       append(stepStages(cfg), app.steerStage(), app.inboxMidTurn()),
		TracerProvider:   o.tp,
		MeterProvider:    o.mp,
		// Only the main Runner sets the tree budget; sub-agent / fan-out /
		// team member Runners inherit the shared counter through ctx.
		TreeBudget: agent.TreeBudget{MaxSteps: cfg.MaxTreeSteps, MaxTokens: cfg.MaxTreeTokens},
		// The main agent is the parent that reacts to upward sub-agent signals
		// (issue 1165); sub-agent Runners do not set a policy (they raise, they
		// do not react). Nil for the inject-and-continue default.
		SignalPolicy: signalPolicyFor(cfg.SignalPolicy),
		// The main agent's turn may break the fan-out barrier on a mid-flight
		// signal and re-plan (issue 1167); off by default. Sub-agent Runners
		// are always pure fan-out-then-join.
		Interruptible: cfg.Interruptible,
		// Grant sub-agent "preempt" signals the authority to cancel siblings only
		// when the operator opts in (issue 1176); nil (default) keeps preempt
		// advisory-only. GrantAllPreempts trusts every configured persona equally.
		PreemptGrant: preemptGrantFor(cfg.AllowPreempt),
	}
	if app.audit != nil {
		// Outermost, so a call refused by anything below it still gets a record.
		runnerCfg.ToolMiddleware = append(runnerCfg.ToolMiddleware, app.audit.wrapToolCall)
	}
	if toolSearch != nil {
		// Ahead of the other stages and gates: a later stage, such as the stuck detector's
		// drop-tools, narrows what the search offered, and a call to a tool
		// that isn't loaded is refused before anything judges it.
		runnerCfg.StepStages = append([]agent.StepStage{toolSearch.StepStage()}, runnerCfg.StepStages...)
		runnerCfg.ToolMiddleware = append(runnerCfg.ToolMiddleware, toolSearch.WrapToolCall)
	}
	// Spotlighting goes before the gate: the gate decides on unmarked
	// arguments, and a call it denies never produces a result to mark.
	if mw := cfg.Spotlight.build(app); mw != nil {
		runnerCfg.ToolMiddleware = append(runnerCfg.ToolMiddleware, mw)
	}
	// Track sits outside the gate, so a call the gate or an extension
	// refuses returns no output and taints nothing.
	if app.taint != nil {
		runnerCfg.ToolMiddleware = append(runnerCfg.ToolMiddleware, app.taint.Track())
	}
	// Built-in commands register before extensions so an extension naming a
	// command the host already owns fails construction instead of being
	// silently overwritten later. Their Run closures capture app and are not
	// invoked here, so registering before the Runner exists is safe.
	app.registerBuiltinCommands()

	// Extensions contribute across every seam at once. They apply after the
	// built-in producers, so their prompt sections and context stages come
	// after the host's own. They apply before the gate below, so their
	// middleware wraps outside it. registerBuiltinCommands has already run, so a
	// collision with a built-in /command is caught here rather than
	// silently shadowing it.
	extMW, err := app.applyExtensions(o.extensions, prov)
	if err != nil {
		app.Close()
		return nil, err
	}
	runnerCfg.ToolMiddleware = append(runnerCfg.ToolMiddleware, extMW...)
	runnerCfg.StepStages = append(runnerCfg.StepStages, app.stepStages...)
	runnerCfg.StepStages = append(runnerCfg.StepStages, o.stepStages...)
	runnerCfg.TurnEnd = app.turnEndHooks
	runnerCfg.ReplyChecks = app.replyChecks
	runnerCfg.HoldReply = cfg.HoldReply
	if app.connections != nil && len(cfg.Connections.StepRoutes) > 0 {
		runnerCfg.StepStages = append(runnerCfg.StepStages,
			StepRouteStage(cfg.Connections.StepRoutes, app.connections.Provider, app.connections.Active))
	}
	if len(app.connectionTools) > 0 {
		runnerCfg.StepStages = append(runnerCfg.StepStages, app.connectionToolsStage())
	}

	// Screening's tool-output strip can go anywhere in the chain, since a
	// fence marker holds no hidden characters. The message chain runs in
	// RunTurn.
	flagReply := func(reason string) {
		app.emit(HostEvent{Kind: HostMessage, Message: "Screening flagged this reply: " + reason})
	}
	if sc, err := cfg.Screening.build(prov, cfg.HoldReply, flagReply); err != nil {
		app.Close()
		return nil, err
	} else {
		app.screen = sc.Chain
		runnerCfg.ToolMiddleware = append(runnerCfg.ToolMiddleware, sc.Tools...)
		if sc.Reply != nil {
			runnerCfg.ReplyChecks = append(runnerCfg.ReplyChecks, sc.Reply)
		}
	}

	// Critique goes after extensions and before the gate. Like the gate it
	// must judge the arguments that will actually execute, so it cannot sit
	// outside middleware that rewrites them; unlike the gate it is automated
	// policy, so it runs first and a call it refuses never reaches the human.
	if mw, err := cfg.Critique.build(prov); err != nil {
		app.Close()
		return nil, err
	} else if mw != nil {
		runnerCfg.ToolMiddleware = append(runnerCfg.ToolMiddleware, mw)
	}

	// The permission gate goes last in the middleware chain so it inspects
	// the arguments that will actually execute, after any earlier entry has
	// rewritten them (see agent.RunnerConfig.ToolMiddleware). Appended only
	// when a policy exists, since a method value on a nil *TieredApproval
	// would panic on the first call rather than allow it.
	// A policy gate runs in its place and calls it.
	if app.policy != nil {
		runnerCfg.ToolMiddleware = append(runnerCfg.ToolMiddleware, app.policy.WrapToolCall)
		runnerCfg.TurnStart = append(runnerCfg.TurnStart, app.policy.TurnStart())
	} else if app.approval != nil {
		runnerCfg.ToolMiddleware = append(runnerCfg.ToolMiddleware, app.approval.WrapToolCall)
	}
	limits, err := newCompactLimits(cfg)
	if err != nil {
		app.Close()
		return nil, err
	}
	app.compactLimits = limits
	// It is there with compaction off too, so a session can turn it on.
	app.compactor = &liveCompactor{provider: prov, keepRecent: defaultKeepRecent, limit: app.CompactAt}
	if cfg.Compaction != nil && cfg.Compaction.KeepRecent > 0 {
		app.compactor.keepRecent = cfg.Compaction.KeepRecent
	}
	runnerCfg.Compactor = app.compactor
	runner, err := agent.NewRunner(runnerCfg)
	if err != nil {
		app.Close()
		return nil, err
	}
	app.runner = runner

	// The fanIn + subscription ctx were built before the servers connected, and
	// the ready-observer has been subscribing each server's event streams; now
	// that the Runner exists, start the consumer that drains them into the
	// injection/trigger policies.
	go app.consumeEvents(app.streams.ctx)
	return app, nil
}

// Close stops event streams, closes every extension, and disconnects every
// server. It stops the streams first, so no trigger's turn is running when
// the extensions close.
func (a *App) Close() {
	// A turn can run on a context that outlives its caller, such as a web
	// request. Closing the App is the last chance to stop it. Close waits for
	// it to unwind, so the turn never uses an extension closed under it.
	a.turns.close()
	a.inbox.close()
	a.turnMu.Lock()
	a.turnMu.Unlock() //nolint:staticcheck // waits for the running turn
	if a.watchStop != nil {
		a.watchStop()
	}
	if a.streams.stop != nil {
		a.streams.stop()
	}
	for _, s := range a.streams.calls {
		s.Stop()
	}
	for _, s := range a.listSubscriptions() {
		s.stop()
	}
	if a.streams.fanIn != nil {
		a.streams.fanIn.Stop()
	}
	// Stop waits for the turn in progress, which streams.stop has canceled.
	// A firing still queued sees the canceled context and runs no turn.
	if a.streams.turns != nil {
		a.streams.turns.Stop()
	}
	a.closeExtensions()
	for _, bt := range a.tasks.all() {
		bt.Cancel(context.Background())
	}
	// The Group owns the server connections' lifecycle: closing it stops the
	// connect/retry goroutines and closes the member clients. Fall back to
	// closing clients directly only if the Group was never built (an early
	// construction error).
	if a.servers.group != nil {
		a.servers.group.Close()
	} else {
		for _, c := range a.servers.clients {
			c.Close()
		}
	}
}

// ServerTools returns the tools exposed by a single connected MCP server, in
// that server's own unqualified naming, with its ToolPrefix in front. It also
// returns a WithToolSource source's tools by that source's id. The /mcp overlay's per-server tool
// view shows this data. found is false for an unknown or not-yet-ready server
// id (app state, not an error). Each server's source is registered in the
// aggregate under its own id, so looking it up by that id returns only that
// server's tools (respecting its Allow filter) and never the meta-tools or
// sub-agents registered under other ids.
func (a *App) ServerTools(ctx context.Context, id string) (defs []core.ToolDef, found bool, err error) {
	if a.sources == nil {
		return nil, false, nil
	}
	return a.sources.SourceTools(ctx, id)
}

// loginSource covers what the host needs from an interactive OAuth token
// source to force a fresh login. It drops the cached token, so the client's
// next connect re-runs the browser authorization-code flow.
// *extauth.OAuthTokenSource satisfies it.
type loginSource interface{ Invalidate() }

// canLogin reports whether an interactive (oauth) auth type is configured for
// the server, so a surface knows when to offer the login action.
func (a *App) canLogin(id string) bool { return a.servers.oauth[id] != nil }

// LoginServer forces a fresh interactive login for an oauth-configured server:
// it drops any cached token and reconnects, so the client's next connect runs
// the browser authorization-code flow again. It is a no-op for an unknown id
// or for a server without an interactive (oauth) auth type. canLogin and the
// server status CanLogin flag tell a surface when to offer it.
func (a *App) LoginServer(id string) {
	src := a.servers.oauth[id]
	if src == nil {
		return
	}
	src.Invalidate()
	a.ReconnectServer(id)
}

// ReconnectServer forces the named MCP server to attempt connecting again: it
// wakes a failed server that is sleeping between backoff retries and un-parks a
// needs-login server (the caller has since logged in). A ready or unknown
// server is a no-op. It is the data-only capability behind the /servers
// reconnect command and the interactive /mcp overlay's reconnect action; the
// surface renders the resulting state transitions from the group observer.
func (a *App) ReconnectServer(id string) {
	if a.servers.group != nil {
		a.servers.group.Reconnect(id)
	}
}

// RunTurn executes one user input, rendering events as they stream. History
// threads across turns; a cancelled or failed turn leaves history at its
// pre-turn state (and persists nothing) so the next attempt is clean. A turn that
// runs out of budget (agent.ErrMaxSteps, agent.ErrContextBudget) is the
// exception. It keeps the user message and what it produced, so a "keep going"
// turn picks up where it stopped. A turn that an extension's turn-end hook
// stopped (agent.ErrTurnStopped) is kept the same way, with the refused answer
// last.
func (a *App) RunTurn(ctx context.Context, input string) error {
	return a.RunTurnWith(ctx, input, TurnOptions{})
}

// TurnOptions are per-turn settings a caller can add to RunTurnWith.
type TurnOptions struct {
	// ResponseSchema asks for the turn's final answer as a JSON document
	// valid against this schema, on the turn-done event's
	// TurnResult.Structured (TurnResult.StructuredError says why when no
	// attempt validated). Empty asks for nothing. Team mode can't take one,
	// so it fails the turn there.
	ResponseSchema core.RawJSON

	// ClientMessageID is an id the client made for this message, such as a
	// UUID a browser generates before it sends. It becomes the turn's id
	// (HostEvent.TurnID), and the user-input event carries it, so the client
	// can match the event to the message it already shows. Submit also uses
	// it to run a resent message only once. Empty gets a generated turn id.
	ClientMessageID string

	// By is a label for the client that sent the message, such as "terminal"
	// or "phone". The user-input event has it, so every surface can show who
	// asked. The model and the policy never see it. A resent message keeps
	// the label it first had.
	By string
}

// RunTurnWith is RunTurn with per-turn options, for a caller such as a
// headless run that wants one structured result.
func (a *App) RunTurnWith(ctx context.Context, input string, opts TurnOptions) error {
	turnID := opts.ClientMessageID
	if turnID == "" {
		turnID = mintTurnID()
	}
	if opts.ResponseSchema.Len() > 0 && a.team != nil {
		err := fmt.Errorf("host: a response schema needs a single agent, not a team")
		a.emit(HostEvent{Kind: HostTurnFailed, Err: err.Error(), TurnID: turnID})
		return err
	}
	return a.runTurns(ctx, turnID, turnInput{text: input, opts: opts, starter: agent.StarterUser})
}

// turnInput is what a turn starts with.
type turnInput struct {
	// text is the user's message, or a trigger's instructions. It is empty for
	// a turn that another session's message starts. The inbox has the message.
	text string
	// label says what started a turn that the user didn't.
	label string
	opts  TurnOptions
	// announced says the input's user-input event was already emitted, which
	// is true of steers that missed their turn.
	announced bool
	starter   agent.TurnStarter
}

// runTurns runs one turn, and then the steers that came too late for it.
func (a *App) runTurns(ctx context.Context, turnID string, in turnInput) error {
	late, err := a.runOneTurn(ctx, turnID, in)
	// Steers that arrived after the turn's last model call run next, already
	// announced when they were queued. A failed turn doesn't drop them: the
	// user said them, and the next turn is where they can still be answered.
	for len(late) > 0 {
		var next error
		late, next = a.runOneTurn(ctx, mintTurnID(), turnInput{text: joinSteers(late), announced: true, starter: agent.StarterUser})
		if err == nil {
			err = next
		}
	}
	return err
}

// runOneTurn runs one turn, turnID, and returns the steers it never drained.
func (a *App) runOneTurn(ctx context.Context, turnID string, in turnInput) (late []string, _ error) {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	input, opts, fromUser := in.text, in.opts, in.starter == agent.StarterUser
	if fromUser {
		a.inbox.userSpoke()
	} else if in.starter == agent.StarterSession && !a.inbox.startTurn() {
		// The turn that just ended read every message.
		return nil, nil
	}
	if !fromUser {
		// The turn printed over the REPL's input marker.
		defer a.promptREPL()
	}
	kept := false
	defer func() { a.inbox.settle(kept) }()
	a.events.beginTurn()
	defer a.events.endTurn()
	if a.session.store != nil {
		// The turn's input, its steers and how it ended join the RunStore with
		// its runner events. One flush at the very end writes them all, after
		// the turn's last event. It runs detached from ctx. Imagine the user
		// cancels a turn. It fails with ctx already done, and that turn is
		// exactly the one worth keeping (issue 71).
		a.framing.Store(true)
		defer func() {
			a.flushEventsLocked(context.WithoutCancel(ctx))
			a.framing.Store(false)
		}()
	}
	// The turn's id is set before steering opens, and cleared after it
	// closes, so a steer always finds the id of the turn it joins.
	ctx = a.turns.start(ctx, turnID)
	defer a.turns.stop()
	a.steer.begin()
	defer func() { late = a.steer.end() }()
	signalTurnStarted(ctx)
	a.waitForServers(ctx)
	a.grants.endTurn()
	defer a.grants.endTurn()
	if fromUser {
		a.triggers.NotifyEngagement()
	}
	if !fromUser {
		// A surface learns of the turn here, as for a trigger's.
		a.emit(HostEvent{Kind: HostTriggerFired, Label: in.label, TurnID: turnID})
	}
	if fromUser && !in.announced {
		a.emit(HostEvent{Kind: HostUserInput, Message: input, TurnID: turnID, ClientMessageID: opts.ClientMessageID, By: opts.By})
	}
	if err := a.startExtensionTurns(ctx); err != nil {
		return nil, a.failTurn(ctx, turnID, err)
	}
	// Screening runs on the message as the user wrote it, before any
	// transform expands it, and before it joins the history.
	if a.screen != nil && fromUser {
		r, err := a.screen.Screen(ctx, input)
		if err == nil && r.Action == agent.ScreenBlock {
			err = fmt.Errorf("%w: %s", ErrMessageBlocked, r.Reason)
		}
		if err != nil {
			return nil, a.failTurn(ctx, turnID, err)
		}
		if r.Action == agent.ScreenFlag {
			a.emit(HostEvent{Kind: HostMessage, Message: "Screening flagged this message: " + r.Reason})
		}
	}
	// This runs before the user message exists, so history keeps the expanded
	// text and the model reads it. It also runs ahead of ensureRunLocked, so a
	// failed transform leaves no empty run in the session list.
	if fromUser {
		transformed, terr := a.transformInput(ctx, input)
		if terr != nil {
			return nil, a.failTurn(ctx, turnID, terr)
		}
		input = transformed
	}
	var given []agent.Message
	switch {
	case fromUser:
		given = []agent.Message{{ID: turnID, Role: agent.RoleUser, Text: input}}
	case input != "":
		given = []agent.Message{{Role: agent.RoleSystem, Text: input}}
	}
	// said is what the turn adds to history before the model runs. It is
	// stored with the answer, or rolled back with the turn.
	before := len(a.history)
	a.history = a.context.runDurable(ctx, a.history, given...)
	said := slices.Clone(a.history[before:])

	persist := a.session.store != nil
	if persist {
		if err := a.ensureRunLocked(ctx); err != nil {
			a.history = a.history[:before]
			return nil, a.failTurn(ctx, turnID, err)
		}
	}
	emit := func(e agent.Event) {
		a.toolCtl.observe(e)
		a.emit(HostEvent{Kind: HostRunnerEvent, RunnerEvent: e, persist: persist})
	}

	// Transient producers run here, after ensureRunLocked, because
	// session-scoped recall derives its namespace from the run id that call
	// creates. See contextPipeline for the full order and its rationale.
	turnMsgs := a.context.runTransient(ctx, a.history)
	var result *agent.TurnResult
	var err error
	if a.team != nil {
		// Team mode: the active member (persisted across turns) drives the turn,
		// looping handoffs internally; result.Messages spans every hop. Member
		// events flow through the Team's OnEvent (attributed render + persist via
		// the sink), so the emit passed here is unused. Persist the ending active
		// agent so it still has control on the next turn.
		a.teamPersist.Store(persist)
		var active string
		result, active, err = a.team.RunTurn(ctx, turnMsgs, turnID, a.activeTeamAgent, emit)
		a.teamPersist.Store(false)
		if err == nil {
			a.activeTeamAgent = active
		}
	} else {
		// Single-agent mode drives the full turn surface so a surface can
		// cancel one in-flight tool call without aborting the turn. Team mode
		// cannot: Team.RunTurn owns its own inner loop and takes no control
		// channel, so an interrupt there falls back to cancelling ctx.
		ctrl := a.toolCtl.start(turnID)
		result, err = a.runner.RunTurn(ctx, agent.TurnRequest{
			History:        turnMsgs,
			Emit:           emit,
			Control:        ctrl,
			ResponseSchema: opts.ResponseSchema,
			TurnID:         turnID,
			Starter:        in.starter,
		})
		a.toolCtl.stop()
	}
	if err != nil {
		// The step cap and the context budget stop a turn that was otherwise
		// fine, so its messages are worth keeping (issues 109 and 7). A
		// turn-end hook's Stop ends a turn normally, and the refused answer
		// is the record the hook asked to keep (#223). Other failures still
		// roll back.
		if result != nil && (errors.Is(err, agent.ErrMaxSteps) || errors.Is(err, agent.ErrContextBudget) ||
			errors.Is(err, agent.ErrTurnStopped)) {
			kept = true
			msgs := agent.DropUnansweredToolCalls(result.Messages)
			a.history = append(a.history, msgs...)
			if persist {
				a.persistTurnLocked(ctx, append(said, msgs...))
			}
			a.endExtensionTurns(ctx, result, err)
			return nil, a.failTurn(ctx, turnID, err)
		}
		a.history = a.history[:before]
		a.endExtensionTurns(ctx, nil, err)
		return nil, a.failTurn(ctx, turnID, err)
	}
	kept = true
	a.history = append(a.history, result.Messages...)
	if persist {
		a.persistTurnLocked(ctx, append(said, result.Messages...))
	}
	a.endExtensionTurns(ctx, result, nil)
	a.emit(HostEvent{Kind: HostTurnDone, Result: result, TurnID: turnID})
	return nil, nil
}

// Tools renders the current merged tool list (the /tools command).
func (a *App) Tools(ctx context.Context) error {
	defs, err := a.sources.Tools(ctx)
	if err != nil {
		return err
	}
	if defs, err = a.toolsFor(ctx, "", defs); err != nil {
		return err
	}
	a.emit(HostEvent{Kind: HostCommandResult, Command: CmdResult{Kind: CmdTools, Tools: defs}})
	return nil
}

// Providers returns the configured connection names and the active one,
// or (nil, "") when no connection registry is configured. Structured so a
// surface (REPL, TUI, web) renders it however it likes.
func (a *App) Providers() (names []string, active string) {
	if a.connections == nil {
		return nil, ""
	}
	return a.connections.Names(), a.connections.Active()
}

// ModelLabel is the human-facing name of the active model for a status line.
// With a connection registry it returns the active connection's name and its
// model id ("openai (gpt-5.5)"). It returns the name alone when the two match
// or the connection names no model. Without a registry it returns the
// single-model identifier.
func (a *App) ModelLabel() string {
	if _, active := a.Providers(); active != "" {
		if m := a.connections.ActiveModel(); m != "" && m != active {
			return active + " (" + m + ")"
		}
		return active
	}
	return a.cfg.Model.Model
}

// SwitchProvider makes name the active chat provider for subsequent
// turns. An unknown name or a build failure leaves the current provider
// in place (the error says which). The swap takes effect on the next
// model call; a turn already streaming finishes on its original provider.
// Every observer gets a HostSessionUpdated.
func (a *App) SwitchProvider(name string) error {
	label, _, err := a.switchProvider(name, false)
	if err != nil {
		return err
	}
	a.announceUpdate("model: "+label, DispatchOptions{})
	return nil
}

// switchProvider switches to name and returns its label, and whether another
// connection was active before. Two clients can switch at once (#760), so the
// connection shown and the provider that answers change under one lock. save
// writes the choice to the config overlay too.
func (a *App) switchProvider(name string, save bool) (label string, changed bool, err error) {
	if a.connections == nil {
		return "", false, fmt.Errorf("host: no connections configured")
	}
	a.switchMu.Lock()
	defer a.switchMu.Unlock()
	was := a.connections.Active()
	p, err := a.connections.SetActive(name)
	if err != nil {
		return "", false, err
	}
	a.providerSwitch.set(p)
	if save {
		a.persistOverlay("provider", func(o *configOverlay) error {
			return o.setActiveConnection(name)
		})
	}
	return a.ModelLabel(), was != name, nil
}

// switchApproval sets the approval mode, saves it to the config overlay, and
// reports whether it was another one before.
func (a *App) switchApproval(mode agent.ApprovalMode) (changed bool) {
	a.switchMu.Lock()
	defer a.switchMu.Unlock()
	was := a.approval.DefaultMode()
	a.approval.SetDefaultMode(mode)
	a.persistOverlay("approval mode", func(o *configOverlay) error {
		return o.setApprovalMode(approvalModeName(mode))
	})
	return was != mode
}

// emit records a host event on the retained log and delivers it synchronously
// to every local observer. See eventSpine.emit for the ordering contract. An
// event that names no run gets the session's current run. HostSessionChanged
// is left alone, because there an empty RunID means the session has no run.
func (a *App) emit(ev HostEvent) (offset int) {
	if ev.RunID == "" && ev.Kind != HostSessionChanged {
		ev.RunID = a.session.currentRunID()
	}
	if ev.Kind == HostRunnerEvent {
		a.owners.stamp(&ev, a.ownerOf)
	}
	if isFraming(ev.Kind) && a.framing.Load() {
		ev.persist = true
	}
	return a.events.emit(a.packEvent(ev))
}

// promptREPL draws the terminal REPL's input marker. The prompt is
// surface chrome, not a host event. The REPL owns it because the REPL is
// the terminal surface's own loop.
func (a *App) promptREPL() {
	if a.replOut != nil {
		fmt.Fprint(a.replOut, "> ")
	}
}

// REPL runs the interactive loop until EOF or /quit. turnCtx wraps each
// turn so the caller's signal handling can cancel the in-flight turn
// without killing the loop.
func (a *App) REPL(ctx context.Context, in io.Reader, turnCtx func() (context.Context, context.CancelFunc)) error {
	if turnCtx == nil {
		turnCtx = func() (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }
	}
	scanner := bufio.NewScanner(in)
	a.promptREPL()
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "":
		case strings.HasPrefix(line, "/"):
			res, err := a.DispatchWith(ctx, line, DispatchOptions{By: localSurface})
			if errors.Is(err, ErrUnknownCommand) {
				a.emit(HostEvent{Kind: HostTurnFailed, Err: fmt.Sprintf("unknown command %q (try /tools, /provider, /session, /quit)", line)})
			} else if err != nil {
				a.emit(HostEvent{Kind: HostTurnFailed, Err: err.Error()})
			} else {
				a.emit(HostEvent{Kind: HostCommandResult, Command: res})
				if res.Quit {
					return nil
				}
			}
		default:
			tctx, cancel := turnCtx()
			a.RunTurnWith(tctx, line, TurnOptions{By: localSurface})
			cancel()
		}
		a.promptREPL()
	}
	return scanner.Err()
}

// stepStages is the host's contribution to the Runner's step chain: the step
// budget note, unless config turns it off, then the stuck detector when
// config adds one.
func stepStages(cfg *Config) []agent.StepStage {
	var out []agent.StepStage
	if cfg.StepBudgetWithin >= 0 {
		out = append(out, agent.StepBudgetStage(cfg.StepBudgetWithin))
	}
	if cfg.Stuck != nil {
		out = append(out, cfg.Stuck.stage())
	}
	return out
}
