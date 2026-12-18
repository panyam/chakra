// Command agentchat is a terminal chat harness over any set of MCP servers.
// Point it at a config (or a server URL) and an OpenAI-compatible model, and
// converse with live tool calls, elicitation prompts, and streaming output.
// It is the reference in-process surface for the agent module.
package main

import (
	"runtime/debug"
	// Root certificates for a machine that has none, such as a minimal
	// container. Without them every HTTPS call to a model fails before the
	// agent does anything (#203). Used only when the system offers no roots.
	_ "golang.org/x/crypto/x509roots/fallback"

	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/chakra/store"
	gormstore "github.com/panyam/chakra/store/gorm"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/mcpkit/core"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// openGormDB opens a GORM handle with SQL logging silenced, shared by the
// run store and the tool-result store so a single --session-store spec
// backs both on one connection.
func openGormDB(dial gorm.Dialector) (*gorm.DB, error) {
	db, err := gorm.Open(dial, &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		return nil, fmt.Errorf("agentchat: opening store: %w", err)
	}
	return db, nil
}

// resolveEmbedder picks the embedder for semantic memory and its vector
// width. The --memory-embed-model flag comes first. It is an explicit
// override and has its own url/key/dim flags. The config's `embedder`
// connection role comes next, through host.BuildEmbedder and the connection's
// dim. With neither set it returns (nil, 0, nil), and memory uses the
// in-memory substring store.
func resolveEmbedder(v *viper.Viper, cfg *host.Config, tp core.TracerProvider) (agent.Embedder, int, error) {
	if em := v.GetString("memory-embed-model"); em != "" {
		embedder, err := provider.NewOpenAIEmbedder(provider.OpenAIEmbedderConfig{
			BaseURL:        v.GetString("memory-embed-url"),
			Model:          em,
			APIKey:         os.Getenv(v.GetString("memory-embed-api-key-env")),
			TracerProvider: tp,
		})
		return embedder, v.GetInt("memory-embed-dim"), err
	}
	if cfg.Connections != nil {
		if conn, ok := cfg.Connections.EmbedderConnection(); ok {
			embedder, err := host.BuildEmbedder(conn, tp)
			return embedder, conn.Dim, err
		}
	}
	return nil, 0, nil
}

// buildSemanticMemoryStore picks the semantic MemoryStore backend for
// --memory-embed-model. A postgres --session-store routes to the durable
// pgvector store over its own handle, and dim sets the pgvector column width.
// That store runs ANN top-k in SQL and survives a restart. Every other spec
// uses the in-process brute-force store. That includes empty, sqlite and
// redis, which have no vector index. Both stores embed client-side through
// embedder, so recall is identical apart from durability and scale.
func buildSemanticMemoryStore(sessionStore string, embedder agent.Embedder, dim int, tp core.TracerProvider) (agent.MemoryStore, error) {
	if strings.HasPrefix(sessionStore, "postgres://") || strings.HasPrefix(sessionStore, "postgresql://") {
		db, err := openGormDB(postgres.Open(sessionStore))
		if err != nil {
			return nil, err
		}
		return gormstore.NewSemanticMemoryStore(db, embedder, gormstore.WithVectorDimensions(dim))
	}
	return store.NewInMemorySemanticStore(embedder, store.WithSemanticTracerProvider(tp))
}

// releaseVersion is set at link time by scripts/install-agentchat.sh, which
// builds a tagged release from a clone, so the binary reports the tag rather
// than the clone's commit.
var releaseVersion string

// agentchatVersion is the agentchat that is running: releaseVersion when
// the build set it, else read from the build (versionFrom).
func agentchatVersion() string {
	if releaseVersion != "" {
		return releaseVersion
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		info = nil
	}
	return versionFrom(info)
}

// versionFrom reads a version from build info: the module version when
// agentchat was installed at a tag, else "devel+" and the first 12
// characters of the commit, with "-dirty" when the tree had changes, else
// "devel" (#335).
func versionFrom(info *debug.BuildInfo) string {
	if info == nil {
		return "devel"
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	var rev string
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "devel"
	}
	v := "devel+" + rev[:min(12, len(rev))]
	if dirty {
		v += "-dirty"
	}
	return v
}

// newRoot builds the CLI. Every flag is env-overridable with the AGENTCHAT_
// prefix (dashes become underscores: --base-url is AGENTCHAT_BASE_URL);
// precedence is flag over env over default, per viper.
func newRoot() (*cobra.Command, *viper.Viper) {
	v := viper.New()
	v.SetEnvPrefix("AGENTCHAT")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()

	root := &cobra.Command{
		Use:          "agentchat",
		Short:        "terminal chat over any set of MCP servers",
		Long:         "agentchat connects MCP servers and an OpenAI-compatible model into a terminal agent:\nlive tool calls, streamed output, schema-driven elicitation prompts, per-server allowlists.",
		Version:      agentchatVersion(),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runChat(v)
		},
	}

	// Persistent so `agentchat exec` takes the same config, workspace and
	// store flags as the interactive modes.
	fl := root.PersistentFlags()
	fl.String("config", "", "path to agentchat JSON config")
	fl.StringSlice("url", nil, "MCP server URL (repeatable; used when no config)")
	fl.String("base-url", "http://localhost:1234/v1", "OpenAI-compatible endpoint (when no config)")
	fl.String("model", "", "model identifier (when no config)")
	fl.String("api-key-env", "", "env var holding the model API key")
	fl.String("instructions", "You are a helpful assistant with access to tools.", "system prompt (when no config)")
	fl.Int("max-steps", 0, "max model calls per turn (0 = default)")
	fl.Int("max-tree-steps", 0, "cap total model steps across a turn's whole sub-agent tree (0 = unbounded)")
	fl.Int("max-tree-tokens", 0, "cap total tokens across a turn's whole sub-agent tree (0 = unbounded)")
	fl.Int("max-event-log", 100000, "cap the in-memory session event log to N entries, evicting the oldest (deep replay from --session-store keeps a persisted session lossless; 0 = unbounded)")
	fl.String("active", "", "override the active chat connection at startup (a name in the config's connections; default = the config's active)")
	fl.Bool("persist-config", false, "persist runtime picks (/provider, /approve) to a sibling <config>.local.json overlay, merged over the base config on the next start (needs --config)")
	fl.String("session-store", "", "session persistence backend: memory | sqlite://path.db | redis://host:port | postgres://user:pass@host:port/db (empty = off)")
	fl.String("session", "", "session run ID to create or resume at startup (needs --session-store)")
	fl.String("ui", "auto", "interface: auto (TUI when interactive) | tui (inline) | notebook (alt-screen, foldable cells) | plain")
	fl.Int("notebook-max-lines", 20, "with --ui notebook, max rows the auto-growing prompt expands to")
	fl.Int("context-window", 0, "model context window in tokens; enables a 'N% context left' gauge in the status line (0 = show token counts only)")
	fl.Bool("no-color", false, "disable color/ANSI styling on every surface (also honored via NO_COLOR / TERM=dumb)")
	fl.Int("offload-threshold", 0, "offload tool results at/over N bytes to a store, feeding the model a stub + read_tool_result (0 = off; blobs use --session-store's backend)")
	fl.String("offload-dir", "", "store offloaded tool results as files under this directory (no server needed); overrides --session-store for blobs")
	fl.Bool("memory", false, "enable working memory: remember/recall/forget tools the model manages across turns (in-memory store)")
	fl.Bool("memory-inject-summary", false, "with --memory, prepend a summary of the scratchpad before each turn (costs tokens; off = recall on demand)")
	fl.Int("memory-summary-max-items", 0, "with --memory-inject-summary, cap the injected summary to the newest N notes (0 = all)")
	fl.Int("memory-summary-max-chars", 0, "with --memory-inject-summary, cap the injected summary's length in characters (0 = no cap)")
	fl.String("memory-embed-model", "", "with --memory, use semantic recall: embedding model for the memory store (empty = substring match)")
	fl.String("memory-embed-url", "http://localhost:1234/v1", "OpenAI-compatible /embeddings endpoint for --memory-embed-model")
	fl.String("memory-embed-api-key-env", "", "env var holding the embeddings API key")
	fl.Int("memory-embed-dim", 1536, "with --memory-embed-model on a postgres --session-store, the pgvector column width (must match the embedding model)")
	fl.Bool("memory-inject-recall", false, "with --memory, inject notes relevant to each user message before the turn (auto-recall; best with --memory-embed-model)")
	fl.Int("memory-recall-top-k", 0, "with --memory-inject-recall, max relevant notes to inject (0 = default 5)")
	fl.Float64("memory-recall-min-score", 0, "with --memory-inject-recall, drop recalled notes below this relevance score (0 = no floor)")
	fl.Bool("memory-session-scoped", false, "with --memory, give each session (--session id) its own memory scratchpad so recall never crosses sessions (needs --session-store; default = one shared scratchpad)")
	fl.Int("compact-tokens", 0, "compact history when its estimated token count exceeds N: summarize the head, keep a recent tail (0 = off)")
	fl.Int("compact-keep-recent", 0, "with --compact-tokens, how many trailing messages to keep verbatim (0 = default 6)")
	fl.StringSlice("workspace", nil, "expose file tools (read/edit/write/list/search) confined to these directories, plus checkpoint /undo. Repeatable: a session that spans repositories passes each one. The first is primary, so a relative path resolves against it (empty = off; there is no default directory on purpose)")
	fl.StringSlice("workspace-exclude", nil, "with --workspace, directories list_files/search_files skip, by base name or path.Match pattern (empty = built-in defaults)")
	fl.Bool("no-checkpoint", false, "with --workspace, skip the file snapshot taken before each write, disabling /undo and /checkpoints")
	fl.String("workspace-config", "", "with --workspace, a JSON file adding what flags cannot express: the exec allowlist (commands the agent may run, sandboxed), language servers, and the repo map. See examples/dogfood/workspace.json")
	fl.String("checkpoint-store", "", "with --workspace, where snapshots live (empty = under the first workspace directory). Worth setting when there are several, since a store inside a workspace is a directory the agent can also read and edit)")
	fl.String("exporter", "", "telemetry exporter: stdout | otlp | auto (empty = off)")
	fl.String("otlp-endpoint", "", "OTLP gRPC endpoint (default localhost:4317)")
	if err := v.BindPFlags(fl); err != nil {
		panic(err)
	}
	root.AddCommand(newExecCmd(v))
	return root, v
}

// appSetup is an App built from agentchat's flags, with what the caller
// needs beside it.
type appSetup struct {
	app   *host.App
	cfg   *host.Config
	store agent.RunStore
	// toolResults is the offload blob store handed to the App, or nil when
	// the App uses its in-memory default.
	toolResults agent.ToolResultStore
	close       func()
}

// buildApp builds the App from the flags, and every agentchat mode shares it.
// The flags cover config, telemetry, session and tool-result stores, memory,
// compaction and the workspace. surfaceOpts are the caller's observers and
// other options. When configure is set, it adjusts the config last, and exec
// sets the approval mode there.
func buildApp(ctx context.Context, v *viper.Viper, surfaceOpts []host.AppOption, configure func(*host.Config) error, out io.Writer, in io.Reader) (*appSetup, error) {
	var closers []func()
	closeAll := func() {
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}
	configPath := v.GetString("config")
	persistConfig := v.GetBool("persist-config") && configPath != ""
	cfg, err := buildConfig(
		configPath,
		persistConfig,
		v.GetStringSlice("url"),
		v.GetString("base-url"),
		v.GetString("model"),
		v.GetString("api-key-env"),
		v.GetString("instructions"),
		v.GetInt("max-steps"),
	)
	if err != nil {
		closeAll()
		return nil, err
	}
	// Tree-budget flags override the config (and apply to the flag-built config
	// too), so the aggregate cost rail can be set without editing JSON.
	// --max-steps overrides the config's cap the same way, so a headless run
	// can be bounded without editing JSON.
	if n := v.GetInt("max-steps"); n > 0 {
		cfg.MaxSteps = n
	}
	if n := v.GetInt("max-tree-steps"); n > 0 {
		cfg.MaxTreeSteps = n
	}
	if n := v.GetInt("max-tree-tokens"); n > 0 {
		cfg.MaxTreeTokens = n
	}
	// The event-log cap defaults to a generous bounded window so a long
	// agentchat session bounds its memory; a config that sets its own value
	// wins, and --max-event-log 0 opts back into an unbounded log.
	if cfg.MaxEventLogRetention == 0 {
		cfg.MaxEventLogRetention = v.GetInt("max-event-log")
	}
	// --active overrides the config's chat connection at startup, so a real
	// provider can be selected by env/flag without editing the config
	// (NewApp validates it).
	if active := v.GetString("active"); active != "" && cfg.Connections != nil {
		cfg.Connections.Active = active
	}

	tp, tpShutdown, err := SetupTelemetry(ctx,
		WithServiceName("agentchat"),
		WithExporter(v.GetString("exporter")),
		WithOTLPEndpoint(v.GetString("otlp-endpoint")),
	)
	if err != nil {
		closeAll()
		return nil, err
	}
	closers = append(closers, func() { tpShutdown(context.Background()) })
	mp, mpShutdown, err := SetupMeter(ctx,
		WithServiceName("agentchat"),
		WithExporter(v.GetString("exporter")),
		WithOTLPEndpoint(v.GetString("otlp-endpoint")),
	)
	if err != nil {
		closeAll()
		return nil, err
	}
	closers = append(closers, func() { mpShutdown(context.Background()) })
	logger, logShutdown, err := SetupLogs(ctx,
		WithServiceName("agentchat"),
		WithExporter(v.GetString("exporter")),
		WithOTLPEndpoint(v.GetString("otlp-endpoint")),
	)
	if err != nil {
		closeAll()
		return nil, err
	}
	closers = append(closers, func() { logShutdown(context.Background()) })

	appOpts := []host.AppOption{
		// "anthropic" connections go through Anthropic's SDK, which caches
		// prompts (#274).
		host.WithConnectionTypes(surfaces.ConnectionTypes()),
		host.WithTracerProvider(tp),
		host.WithMeterProvider(mp),
		host.WithLogger(logger),
	}
	appOpts = append(appOpts, surfaceOpts...)
	if persistConfig {
		appOpts = append(appOpts, host.WithConfigOverlay(configPath))
	}
	sessionStore := v.GetString("session-store")
	var toolResults agent.ToolResultStore
	st, err := surfaces.RunStoreFromSpec(sessionStore)
	if err != nil {
		closeAll()
		return nil, err
	}
	if st != nil {
		appOpts = append(appOpts, host.WithRunStore(st))
	}

	if threshold := v.GetInt("offload-threshold"); threshold > 0 {
		cfg.Offload = &host.OffloadConfig{ThresholdBytes: threshold}
	}

	if v.GetBool("memory") {
		cfg.Memory = &host.MemoryConfig{
			InjectSummary:   v.GetBool("memory-inject-summary"),
			SummaryMaxItems: v.GetInt("memory-summary-max-items"),
			SummaryMaxChars: v.GetInt("memory-summary-max-chars"),
			InjectRecall:    v.GetBool("memory-inject-recall"),
			RecallTopK:      v.GetInt("memory-recall-top-k"),
			RecallMinScore:  v.GetFloat64("memory-recall-min-score"),
			SessionScoped:   v.GetBool("memory-session-scoped"),
		}
		// A semantic store makes recall similarity-ranked instead of
		// substring. The embedder is resolved from the --memory-embed-model
		// flag (override) or the config's `embedder` connection role. With
		// neither, memory keeps the in-memory substring default.
		embedder, dim, err := resolveEmbedder(v, cfg, tp)
		if err != nil {
			closeAll()
			return nil, err
		}
		if embedder != nil {
			st, err := buildSemanticMemoryStore(v.GetString("session-store"), embedder, dim, tp)
			if err != nil {
				closeAll()
				return nil, err
			}
			appOpts = append(appOpts, host.WithMemoryStore(st))
		}
	}

	if ct := v.GetInt("compact-tokens"); ct > 0 {
		cfg.Compaction = &host.CompactionConfig{MaxTokens: ct, KeepRecent: v.GetInt("compact-keep-recent")}
	}

	// --workspace turns on the file tools and the checkpoint that guards their
	// writes, and --workspace-config adds exec and LSP. With --workspace unset
	// the extensions are nil, so the no-workspace path behaves as before.
	wsCfg, err := workspaceConfig(v)
	if err != nil {
		closeAll()
		return nil, err
	}
	wsCfg.Offloading = cfg.Offload != nil
	wsExts, err := surfaces.WorkspaceExtensions(wsCfg)
	if err != nil {
		closeAll()
		return nil, err
	}
	if len(wsExts) > 0 {
		appOpts = append(appOpts, host.WithExtension(wsExts...))
	}
	skillDirs, err := surfaces.WorkspaceSkillDirs(wsCfg)
	if err != nil {
		closeAll()
		return nil, err
	}
	appOpts = append(appOpts, host.WithSkillDirs(skillDirs...), host.WithRoots(wsCfg.Roots...))

	if configure != nil {
		if err := configure(cfg); err != nil {
			closeAll()
			return nil, err
		}
	}
	// Offload can come from --offload-threshold, config.json or configure.
	// Whichever set it, blobs go where --offload-dir or --session-store say,
	// so a resumed session's stubs still resolve (#93).
	if cfg.Offload != nil {
		if toolResults, err = surfaces.ToolResultStoreFromSpec(sessionStore, v.GetString("offload-dir")); err != nil {
			closeAll()
			return nil, err
		}
		if toolResults != nil {
			appOpts = append(appOpts, host.WithToolResultStore(toolResults))
		}
	}
	app, err := host.NewApp(cfg, out, in, appOpts...)
	if err != nil {
		closeAll()
		return nil, err
	}
	closers = append(closers, app.Close)
	return &appSetup{app: app, cfg: cfg, store: st, toolResults: toolResults, close: closeAll}, nil
}

func runChat(v *viper.Viper) error {
	ctx := context.Background()
	mode := uiMode(v.GetString("ui"))
	// One color decision (flag → NO_COLOR → TERM=dumb) drives every surface. It
	// sets the lipgloss profile for the overlay/status/notebook chrome, and it
	// reaches the host's ANSI renderer and glamour through the observers below
	// (issue 1063 E1/E2).
	colorEnabled := resolveColorEnabled(v.GetBool("no-color"), os.LookupEnv)
	applyLipglossProfile(colorEnabled)
	sizer := newTTYSizer()
	surfaceOpts := []host.AppOption{host.WithObserver(sizer)}
	var surface *tuiObserver
	var nbSurface *nbObserver
	switch mode {
	case "tui":
		surface = newTUIObserver(colorEnabled)
		surfaceOpts = append(surfaceOpts, host.WithObserver(surface))
	case "notebook":
		nbSurface = newNBObserver(colorEnabled)
		surfaceOpts = append(surfaceOpts, host.WithObserver(nbSurface))
	default:
		// The plain REPL uses the host's auto-created renderer; register a
		// color-resolved one explicitly so --no-color reaches it too (the
		// auto default follows only the environment).
		surfaceOpts = append(surfaceOpts, host.WithObserver(host.NewTerminalRendererColor(os.Stdout, colorEnabled)))
	}
	setup, err := buildApp(ctx, v, surfaceOpts, nil, os.Stdout, os.Stdin)
	if err != nil {
		return err
	}
	defer setup.close()
	app, cfg, st := setup.app, setup.cfg, setup.store
	sizer.attach(app)

	if session := v.GetString("session"); session != "" {
		if st == nil {
			return fmt.Errorf("agentchat: --session needs --session-store")
		}
		if err := app.AttachRun(ctx, session); err != nil {
			return err
		}
		fmt.Printf("agentchat: session %s\n", session)
	}

	window := v.GetInt("context-window")
	switch mode {
	case "tui":
		return runTUI(app, surface, window)
	case "notebook":
		return runNotebook(app, nbSurface, v.GetInt("notebook-max-lines"), window)
	}

	fmt.Print(startupBanner(app, &cfg.Servers))

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT)
	// Ctrl-C escalates. The first press cancels whatever tool calls are in
	// flight and lets the turn continue, so the model sees "cancelled by user"
	// and can react; the second aborts the turn outright. Escalating matters
	// because the common case is one wedged tool call, and throwing away the
	// whole turn to escape it loses the reasoning that got there.
	//
	// Sometimes a press has nothing to interrupt. No call is in flight, or the
	// app is in team mode, where Team owns its own loop. Then the interrupt
	// reports false and the press falls straight through to the hard abort, so
	// Ctrl-C is never a no-op.
	turnCtx := func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			for {
				select {
				case <-sigs:
					if app.InterruptToolCalls() {
						fmt.Println("^C interrupting tool call; Ctrl-C again to abort the turn.")
						continue
					}
					cancel()
					return
				case <-ctx.Done():
					return
				}
			}
		}()
		return ctx, cancel
	}

	return app.REPL(context.Background(), os.Stdin, turnCtx)
}

// startupBanner is the line printed once the App is built. It names the model
// through app.ModelLabel(), and the status line uses the same label. With
// connections configured, cfg.Model is empty (#61), so the label is the active
// connection. In the single-connection quick-start, the label is cfg.Model.
func startupBanner(app *host.App, servers *[]host.ServerConfig) string {
	return fmt.Sprintf("agentchat: %d server(s), model %s. /tools /history /quit; Ctrl-C interrupts a tool call, twice aborts the turn.\n", len(*servers), app.ModelLabel())
}

func main() {
	// Under bwrap, a command reaches Network's proxy through this binary
	// started again as a bridge (#533).
	exec.HandleBridge()
	root, _ := newRoot()
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "agentchat:", err)
		var ee *exitError
		if errors.As(err, &ee) {
			os.Exit(ee.code)
		}
		os.Exit(1)
	}
}

// workspaceConfig assembles the workspace from its flags and the optional
// --workspace-config file.
//
// An unset --workspace-exclude arrives from viper as an empty slice.
// files.Config would read that slice as "exclude nothing" rather than "use the
// defaults". Passing nil for the empty case keeps the built-in list. As a
// result the CLI can't express "exclude nothing", and that is the better of
// the two things to lose.
func workspaceConfig(v *viper.Viper) (surfaces.WorkspaceConfig, error) {
	var exclude []string
	if ex := v.GetStringSlice("workspace-exclude"); len(ex) > 0 {
		exclude = ex
	}
	cfg := surfaces.WorkspaceConfig{
		Roots:           v.GetStringSlice("workspace"),
		Exclude:         exclude,
		CheckpointStore: v.GetString("checkpoint-store"),
		NoCheckpoint:    v.GetBool("no-checkpoint"),
	}
	err := cfg.LoadFile(v.GetString("workspace-config"))
	return cfg, err
}

// buildConfig merges the config file with quick-start settings. A config
// file wins for everything it specifies, and url/model cover the no-file case.
func buildConfig(path string, persist bool, urls []string, baseURL, model, apiKeyEnv, instructions string, maxSteps int) (*host.Config, error) {
	if path != "" {
		if persist {
			// /provider and /approve persist runtime picks to the sibling
			// <config>.local.json overlay. Merge that overlay over the base
			// config.
			return host.LoadConfigWithOverlay(path)
		}
		return host.LoadConfig(path)
	}
	if len(urls) == 0 || model == "" {
		return nil, fmt.Errorf("agentchat: need --config, or --model plus at least one --url")
	}
	cfg := &host.Config{
		Model:        host.ModelConfig{BaseURL: baseURL, Model: model, APIKeyEnv: apiKeyEnv},
		Instructions: instructions,
		MaxSteps:     maxSteps,
	}
	for i, u := range urls {
		cfg.Servers = append(cfg.Servers, host.ServerConfig{ID: fmt.Sprintf("srv%d", i+1), URL: u})
	}
	return cfg, cfg.Validate()
}
