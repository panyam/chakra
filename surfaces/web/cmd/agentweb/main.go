// Command agentweb serves the agent host over the Connect web bridge. It is
// the browser analogue of the terminal agentchat, and like agentchat it is a
// thin surface over host.App (issue 1196). It loads a host config, builds one
// App, and serves the HostService and the DockView + Solid frontend (issue
// 1197) on one servicekit listener.
//
// `--demo` skips the config and builds an App over an offline, inexhaustible
// demo provider. So `go run ./cmd/agentweb --demo` serves a working, streaming
// surface with no model or MCP server to configure. Use it to run the surface
// or take screenshots.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/agentsmd"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	agentsurfaces "github.com/panyam/chakra/surfaces"
	"github.com/panyam/chakra/surfaces/internal/telemetry"
	"github.com/panyam/chakra/surfaces/presets"
	"github.com/panyam/chakra/surfaces/profiles"
	web "github.com/panyam/chakra/surfaces/web"
	"github.com/panyam/mcpkit/core"
)

func main() {
	// Under bwrap, a command reaches Network's proxy through this binary
	// started again as a bridge (#533).
	exec.HandleBridge()
	// App Engine and similar hosts say which port to listen on through $PORT.
	defaultAddr := ":8090"
	if port := os.Getenv("PORT"); port != "" {
		defaultAddr = ":" + port
	}
	addr := flag.String("addr", defaultAddr, "address to listen on (default :$PORT when PORT is set)")
	configPath := flag.String("config", "", "path to a host config JSON (servers, model, policies)")
	// A host that can't pass flags (App Engine's app.yaml sets env_variables)
	// sets these two through AGENTWEB_DEMO and AGENTWEB_ALLOW_ORIGIN instead.
	profile := flag.String("profile", "", "a folder with config.json and workspace.json, such as examples/dogfood, or a name under ~/.chakra/profiles. Sessions go in ~/.chakra/profiles/<name>, or in $"+profiles.FolderEnv+". One server runs a profile at a time, and agentchat up attaches to it. A flag wins over the profile")
	demo := flag.Bool("demo", os.Getenv("AGENTWEB_DEMO") != "", "run over an offline streaming demo provider (no config needed; default on when AGENTWEB_DEMO is set)")
	sessionStore := flag.String("session-store", "", "session persistence backend: memory | sqlite://path.db | redis://host:port | postgres://user:pass@host:port/db (empty = off, sessions live only in memory)")
	blobDir := flag.String("blob-dir", "", "with -session-store, keep each session's images and big tool results in <dir>/<session id>/blobs (empty = a folder beside the sqlite file; with redis or postgres, images are stored inline and big results only in memory)")
	var workspace repeatedPath
	flag.Var(&workspace, "workspace", "expose file tools (read/edit/write/list/search) confined to these directories, plus checkpoint /undo. Repeatable: a session that spans repositories passes each one. The first is primary (empty = off; there is no default directory on purpose)")
	instructions := flag.String("instructions", "", "with --workspace, how AGENTS.md and the like load: chakra, codex, claude, cursor, or off (default: the workspace config's \"instructions\", else chakra)")
	workspaceConfig := flag.String("workspace-config", "", "with --workspace, a JSON file adding the exec allowlist (commands the agent may run, sandboxed), language servers, and the repo map. See examples/dogfood/workspace.json")
	noCheckpoint := flag.Bool("no-checkpoint", false, "with --workspace, skip the file snapshot taken before each write, disabling /undo and /checkpoints")
	checkpointStore := flag.String("checkpoint-store", "", "with --workspace, where snapshots live (empty = under the first workspace directory). Worth setting so the store sits outside what the agent can read and edit")
	allowOrigin := flag.String("allow-origin", os.Getenv("AGENTWEB_ALLOW_ORIGIN"), "comma-separated origins, besides localhost, allowed to call the API (e.g. mymac.local or *.example.com). A page opened by IP address, such as a phone's on the same network, needs no entry")
	var public publicURLs
	flag.Var(&public, "public-url", "an address that reaches this server from elsewhere, such as a tunnel's https://devbox.example.com. Share shows a link and a QR code for it, and pages opened there may call the API. Repeatable (default $AGENTWEB_PUBLIC_URL, comma-separated)")
	watchWindow := flag.Duration("watch-window", envDuration("AGENTWEB_WATCH_WINDOW"), "end each event stream after this long so the client reconnects (e.g. 3s). For hosts that buffer whole responses, such as App Engine standard; 0 keeps streams open")
	byok := flag.Bool("byok", os.Getenv("AGENTWEB_BYOK") != "", "bring your own key: each CreateSession names its provider and key, there is no default session, and sessions are reachable only by id. --config, when given, supplies everything but the model (default on when AGENTWEB_BYOK is set)")
	accessToken := flag.String("access-token", os.Getenv("AGENTWEB_ACCESS_TOKEN"), "require this token in the X-Agentweb-Token header on every API call (default $AGENTWEB_ACCESS_TOKEN). Set it whenever the server is reachable by anyone but you")
	model := flag.String("model", "", "override the model of the active connection (or of the config's single model) at startup")
	active := flag.String("active", "", "override the active chat connection at startup (a name in the config's connections; default = the config's active)")
	preset := flag.String("preset", "", "how a session's agent behaves unless it picks another: \"coding\", \"reviewer\" (can't edit), a folder under ~/.chakra/presets, or a path to one. \"a,b\" combines two, and \"a,-stuck\" leaves a part out")
	var mem memoryOptions
	mem.addFlags(flag.CommandLine)
	compactTokens := flag.Int("compact-tokens", 0, "compact history when its estimated token count exceeds N: summarize the head, keep a recent tail (0 = the config's compaction)")
	compactKeepRecent := flag.Int("compact-keep-recent", 0, "with --compact-tokens, how many trailing messages to keep verbatim (0 = default 6)")
	exporter := flag.String("exporter", "", "telemetry exporter: stdout | otlp | auto (empty = off)")
	otlpEndpoint := flag.String("otlp-endpoint", "", "OTLP gRPC endpoint (default localhost:4317)")
	var co codingOptions
	flag.StringVar(&co.dir, "coding", "", "also serve the coding agent at /code/, built from this directory's config.json and workspace.json (e.g. examples/coding-harness)")
	flag.Var((*repeatedPath)(&co.workspace), "coding-workspace", "with --coding, a folder coding sessions can work in, such as a repository. Repeatable: a new session picks one or more of them, and nothing outside them")
	flag.StringVar(&co.fixture, "coding-fixture", "", "with --coding, a directory copied into a fresh git repository for each coding session, instead of --coding-workspace")
	flag.StringVar(&co.active, "coding-active", "", "with --coding, the connection in its config.json to use (default: that config's active)")
	flag.StringVar(&co.model, "coding-model", "", "with --coding, override that connection's model")
	flag.BoolVar(&co.demo, "coding-demo", false, "with --coding, run coding sessions on a scripted model that fixes examples/coding-harness's fixture, so /code/ needs no key (--coding-active and --coding-model are ignored)")
	flag.StringVar(&co.instructions, "coding-instructions", "", "with --coding, how AGENTS.md and the like load for coding sessions (default: its workspace.json's)")
	flag.StringVar(&co.stateDir, "coding-state", "", "with --coding, the directory that holds a folder per coding session, with its checkpoints and fixture copy (default: agentweb-coding in the system temp dir)")
	flag.Parse()
	if err := public.fromEnv(); err != nil {
		log.Fatalf("agentweb: %v", err)
	}
	claim, err := useProfile(flag.CommandLine, *profile, *demo, workspace)
	if err != nil {
		log.Fatalf("agentweb: %v", err)
	}

	// A configured --session-store makes web sessions durable. Each session_id
	// is a run id. When a restart drops a session, the next request rehydrates
	// it from the store. An empty spec leaves the manager as a pure in-memory
	// cache.
	store, err := agentsurfaces.SessionStoreFromSpec(*sessionStore, *blobDir)
	if err != nil {
		log.Fatalf("agentweb: %v", err)
	}
	// One manager builds a fresh App per web session from the same config, so a
	// CreateSession over the wire mints an independent conversation. Every App
	// attaches the same store (buildApp), so a session it hosts persists. The
	// SessionManager holds them all. It creates a default session at startup,
	// and a request with an empty session_id uses it, so the single-surface
	// flow works as before.
	opts := appOptions{
		configPath:      *configPath,
		demo:            *demo,
		active:          *active,
		model:           *model,
		store:           store,
		workspace:       workspace,
		workspaceConfig: *workspaceConfig,
		checkpointStore: *checkpointStore,
		noCheckpoint:    *noCheckpoint,
		instructions:    *instructions,
		preset:          *preset,
	}
	if *compactTokens > 0 {
		opts.compaction = &host.CompactionConfig{MaxTokens: *compactTokens, KeepRecent: *compactKeepRecent}
	}
	if opts.memory, err = mem.spec(opts, *sessionStore, *byok); err != nil {
		log.Fatalf("agentweb: %v", err)
	}
	if *exporter != "" {
		tel, err := telemetry.Setup(context.Background(), telemetry.WithServiceName("agentweb"),
			telemetry.WithExporter(*exporter), telemetry.WithOTLPEndpoint(*otlpEndpoint))
		if err != nil {
			log.Fatalf("agentweb: %v", err)
		}
		defer tel.Shutdown(context.Background())
		opts.telemetry = tel
	}
	if _, err := presets.Parse(opts.preset); err != nil {
		log.Fatalf("agentweb: --preset: %v", err)
	}
	if err := checkInstructions(opts.instructions); err != nil {
		log.Fatalf("agentweb: %v", err)
	}
	mgr := newSessionManager(&opts)
	svcOpts := []web.Option{web.WithWatchWindow(*watchWindow)}
	if !*byok {
		svcOpts = append(svcOpts, server.WithPresets(sessionPresets()))
	}
	if co.dir != "" {
		if *byok {
			log.Fatalf("agentweb: --coding needs the server's own keys, so it can't be used with --byok")
		}
		co.store = store
		co.sessions = mgr
		// Coding sessions share chat's stores, memory flags and telemetry.
		// They have --coding-instructions of their own.
		co.spec = opts.spec(nil)
		co.spec.Instructions = ""
		prof, err := codingProduct(co)
		if err != nil {
			log.Fatalf("agentweb: %v", err)
		}
		svcOpts = append(svcOpts, web.WithProduct(prof))
		fmt.Fprintln(os.Stderr, "agentweb: the coding agent is at /code/ on this server")
	}
	if *byok {
		// Each CreateSession names a provider, and its session is built from
		// that provider. No session exists until the first CreateSession. A
		// default session would need a key of its own, and anyone could reach
		// it.
		svcOpts = append(svcOpts,
			web.WithSessionBuilder(func(ctx context.Context, spec *webv1.ProviderSpec) (*host.App, error) {
				return buildSessionApp(opts, spec)
			}),
			web.WithPrivateSessions())
		serveWith(*addr, *allowOrigin, *accessToken, public, mgr, claim, svcOpts)
		return
	}
	folders, err := workspaceFolders("--workspace", workspace)
	if err != nil {
		log.Fatalf("agentweb: %v", err)
	}
	svcOpts = append(svcOpts, web.WithChatSources(chatSources(folders)...))
	first := opts
	first.sessionID = web.DefaultSessionID
	defaultApp, err := buildApp(first)
	if err != nil {
		log.Fatalf("agentweb: %v", err)
	}
	if store != nil {
		// Give the default session a run too, so single-surface use (an empty
		// session_id) also survives a restart. AttachRun is create-or-resume, so
		// a restart with the same store resumes the prior default conversation.
		if err := defaultApp.AttachRun(context.Background(), web.DefaultSessionID); err != nil {
			log.Fatalf("agentweb: attaching default session run: %v", err)
		}
	}
	mgr.SetDefault(defaultApp)
	serveWith(*addr, *allowOrigin, *accessToken, public, mgr, claim, svcOpts)
}

// serveWith listens on addr and serves mgr's sessions behind the origin guard
// and, when token is set, the token guard, until the process is stopped.
// claim, when there is a profile, gets the server's address.
func serveWith(addr, allowOrigin, token string, public []string, mgr *web.SessionManager, claim *profiles.Claim, svcOpts []web.Option) {
	ln, err := net.Listen("tcp", addr)
	if errors.Is(err, syscall.EADDRINUSE) {
		log.Fatalf("agentweb: another program is listening on %s. Stop it, or pick another port with --addr", addr)
	}
	if err != nil {
		log.Fatalf("agentweb: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if claim != nil {
		if err := claim.Listening(strings.TrimSuffix(serveURLs(addr, port, nil)[0], "/")); err != nil {
			log.Fatalf("agentweb: %v", err)
		}
	}
	svcOpts = append(svcOpts, web.WithLinks(web.Links{
		Addresses:     func() []string { return linkAddresses(addr, port, interfaces(), mainIP(), public) },
		TokenRequired: token != "",
	}))
	handler := guarded(web.HandlerWithSessions(mgr, svcOpts...), allowOrigin, token, public)
	// On an error the list is empty, and the localhost URL still prints.
	ifaces, _ := net.InterfaceAddrs()
	fmt.Fprintf(os.Stderr, "agentweb serving at (Connect: /%s, Ctrl-C to stop)\n", "chakra.web.v1.HostService")
	for _, u := range serveURLs(addr, port, ifaces) {
		fmt.Fprintf(os.Stderr, "  %s\n", u)
	}
	if token == "" && !isLoopback(addr) {
		fmt.Fprintln(os.Stderr, "note: anyone who can reach this server controls the agent. Restrict it with --addr localhost:<port> or --access-token")
	}
	err = serve(context.Background(), ln, handler)
	mgr.CloseAll()
	if err != nil {
		log.Fatalf("agentweb: serve: %v", err)
	}
}

// guarded puts h behind the origin and token checks. A page opened at a public
// URL has that origin, so those may call the API too.
func guarded(h http.Handler, allowOrigin, token string, public []string) http.Handler {
	return server.Guard(h, server.GuardOptions{Token: token, AllowOrigins: append(strings.Split(allowOrigin, ","), public...)})
}

// envDuration reads a duration from the environment, or 0 when unset. A
// malformed value is fatal, so a typo in app.yaml doesn't quietly turn into 0.
func envDuration(name string) time.Duration {
	v := os.Getenv(name)
	if v == "" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		log.Fatalf("agentweb: %s=%q: %v", name, v, err)
	}
	return d
}

// serveURLs lists the URLs that open a server listening on addr, with the port
// its listener got. On every interface those are localhost and each of the
// machine's IPv4 addresses in ifaces that another device could reach.
func serveURLs(addr string, port int, ifaces []net.Addr) []string {
	at := func(host string) string {
		return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/"
	}
	host, _, _ := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); host != "" && (ip == nil || !ip.IsUnspecified()) {
		return []string{at(host)}
	}
	urls := []string{at("localhost")}
	for _, a := range ifaces {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsGlobalUnicast() {
			urls = append(urls, at(n.IP.String()))
		}
	}
	return urls
}

// isLoopback reports whether addr only listens on the loopback interface.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// appOptions holds the flags buildApp needs. The factory builds every session
// from these same settings.
type appOptions struct {
	configPath      string
	demo            bool
	active          string
	model           string
	store           agent.RunStore
	workspace       []string
	workspaceConfig string
	checkpointStore string
	noCheckpoint    bool
	instructions    string
	preset          string
	memory          *agentsurfaces.MemorySpec
	compaction      *host.CompactionConfig
	telemetry       *telemetry.Providers
	// sessions and sessionID let the session message the server's others.
	// A --byok session has no sessionID here, since its sessions are private.
	sessions  *web.SessionManager
	sessionID string
}

// newSessionManager makes the manager of chat sessions built from o. It sets
// o.sessions, so each one can message the others.
func newSessionManager(o *appOptions) *web.SessionManager {
	o.sessions = web.NewSessionManagerFor(func(_ context.Context, s web.SessionSpec) (*host.App, error) {
		each := *o
		each.sessionID = s.ID
		if s.Preset != "" {
			each.preset = s.Preset
		}
		return buildApp(each)
	}, o.store)
	return o.sessions
}

// spec is what every session of this server shares. options are the ones a
// caller adds, such as its provider.
func (o appOptions) spec(cfg *host.Config, options ...host.AppOption) agentsurfaces.AppSpec {
	s := agentsurfaces.AppSpec{
		Config:       cfg,
		Instructions: o.instructions,
		RunStore:     o.store,
		Memory:       o.memory,
		Compaction:   o.compaction,
		Options:      options,
		// The shell reads outside the workspace, so the file tools do too.
		Outside: host.OutsideAllow,
	}
	if o.sessions != nil && o.sessionID != "" {
		s.Options = append(s.Options, host.WithExtension(o.sessions.Messaging(o.sessionID)))
	}
	if o.telemetry != nil {
		s.TracerProvider, s.MeterProvider, s.Logger = o.telemetry.Tracer, o.telemetry.Meter, o.telemetry.Logger
	}
	return s
}

// sessionPresets lets a client pick any preset by name. Their folders are on
// this machine, so it can't pick one by path.
func sessionPresets() server.Presets {
	return server.Presets{
		List: func() []server.Preset {
			var out []server.Preset
			for _, p := range presets.List() {
				out = append(out, server.Preset{Name: p.Name, Description: p.Description})
			}
			return out
		},
		Check: func(spec string) error {
			_, err := presets.ParseNames(spec)
			return err
		},
	}
}

// checkInstructions rejects an --instructions value that names no preset. It
// runs at startup, so the error shows before the first session.
func checkInstructions(name string) error {
	if name == "" || name == "off" {
		return nil
	}
	_, err := agentsmd.Preset(name)
	return err
}

// buildApp builds one App. The SessionManager calls it for the default session
// and for every CreateSession. In demo mode it wires the offline demo provider,
// and otherwise it loads the host config. The web surface renders in the
// browser from the event stream, so buildApp sends the App's own terminal
// renderer to io.Discard. Events reach clients through Subscribe / Watch.
// buildApp attaches a non-nil store to every App (host.WithRunStore), so every
// session persists its turns, the default one included. The store-backed
// SessionManager relies on that when it rehydrates a dropped session.
func buildApp(o appOptions) (*host.App, error) {
	// The demo path and the config path both use build, so the two can't offer
	// different tools.
	build := func(spec agentsurfaces.AppSpec) (*host.App, error) {
		spec.Workspace = agentsurfaces.WorkspaceConfig{Roots: o.workspace, NoCheckpoint: o.noCheckpoint, CheckpointStore: o.checkpointStore}
		preset, err := presets.Parse(o.preset)
		if err != nil {
			return nil, err
		}
		preset.Apply(spec.Config)
		if err := preset.LoadWorkspace(&spec.Workspace, o.workspaceConfig); err != nil {
			return nil, err
		}
		spec.Options = append(spec.Options, allowedRoots(spec.Config, o.workspace...))
		return agentsurfaces.BuildApp(spec)
	}
	if o.demo {
		// Wire two delegate personas and a low offload threshold, so a demo
		// turn exercises the whole observability surface. The scripted provider
		// fans out to researcher and analyst (sub-agent tree and tool calls).
		// The researcher's long reply comes back offloaded (tool inspector
		// stub). Reported usage moves the budget gauges.
		cfg := &host.Config{
			Model: host.ModelConfig{BaseURL: "http://demo", Model: "agentweb-demo"},
			SubAgents: []host.SubAgentConfig{
				{Name: "researcher", Description: "gathers background on a topic", Instructions: "You are a research sub-agent."},
				{Name: "analyst", Description: "assesses risks and trade-offs", Instructions: "You are a risk-analysis sub-agent."},
			},
			Offload: &host.OffloadConfig{ThresholdBytes: 300, PreviewLen: 120},
			// Gate the researcher delegate behind an approval "ask" and let
			// everything else auto-run, so a demo turn raises exactly one
			// elicitation. The prompt broadcasts to every surface, and answering
			// it on any surface retracts it on the others. This build (issue
			// 1199) exists to demonstrate that retraction.
			Approval: &host.ApprovalConfig{Mode: "allow", Rules: map[string]string{"researcher": "ask"}},
		}
		return build(o.spec(cfg, host.WithProvider(demoProvider{}), host.WithElicitationUI(demoElicitUI)))
	}
	if o.configPath == "" {
		return nil, fmt.Errorf("--config <path> is required (or pass --demo for the offline streaming demo)")
	}
	cfg, err := host.LoadConfig(o.configPath)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	spec := o.spec(cfg, host.WithElicitationUI(awaitSurface))
	spec.Active, spec.Model = o.active, o.model
	return build(spec)
}

// buildSessionApp builds the App for a --byok session. The session's
// CreateSession names the provider. "demo" gets the offline demo App. Any
// other type gets a connection built with the browser's key. That connection
// runs over --config's servers and policies when --config is given, and over
// a bare config otherwise. Errors name the field to fix and never include the
// key.
func buildSessionApp(o appOptions, spec *webv1.ProviderSpec) (*host.App, error) {
	if spec == nil || spec.GetType() == "" {
		return nil, fmt.Errorf("this server needs a provider for each session: set provider.type (and model and api_key)")
	}
	if spec.GetType() == "demo" {
		o.demo = true
		return buildApp(o)
	}
	if spec.GetModel() == "" {
		return nil, fmt.Errorf("provider %q: model is required", spec.GetType())
	}
	conn := host.ConnectionConfig{Type: spec.GetType(), BaseURL: spec.GetBaseUrl(), Model: spec.GetModel(), APIKey: spec.GetApiKey()}
	p, err := agentsurfaces.ConnectionTypes().Build(conn)
	if err != nil {
		return nil, fmt.Errorf("provider %q: %w", spec.GetType(), err)
	}
	cfg := &host.Config{}
	if o.configPath != "" {
		if cfg, err = host.LoadConfig(o.configPath); err != nil {
			return nil, fmt.Errorf("load config: %w", err)
		}
		cfg.Connections = nil
	}
	// The surfaces show this model label. The provider makes the model calls.
	cfg.Model = host.ModelConfig{BaseURL: "byok://" + spec.GetType(), Model: spec.GetModel()}
	// A visitor's session gets no workspace, even when --workspace is set.
	return agentsurfaces.BuildApp(o.spec(cfg, host.WithProvider(p), host.WithElicitationUI(awaitSurface), allowedRoots(cfg)))
}

// allowedRoots keeps /add-dir inside the directories a session of cfg was
// given: the config's own roots and dirs. Anyone who can reach the server can
// send the command.
func allowedRoots(cfg *host.Config, dirs ...string) host.AppOption {
	return host.WithAllowedRoots(append(slices.Clone(cfg.Roots), dirs...)...)
}

// awaitSurface is the local elicitation responder outside --demo. agentweb has
// no terminal, and the host's default responder reads the empty input above,
// hits EOF and declines every ask before a browser can answer it (issue 121).
// This one never answers, so the first surface to call RespondToAsk wins, and
// a cancelled turn still unblocks it through ctx.
func awaitSurface(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
	<-ctx.Done()
	return core.ElicitationResult{}, ctx.Err()
}

// repeatedPath collects a flag given more than once, so --workspace can name
// several directories. The stdlib flag package has no slice type. Splitting
// one value on commas would break on a path that contains a comma.
type repeatedPath []string

func (r *repeatedPath) String() string { return strings.Join(*r, ",") }

func (r *repeatedPath) Set(v string) error {
	if v == "" {
		return fmt.Errorf("empty workspace path")
	}
	*r = append(*r, v)
	return nil
}
