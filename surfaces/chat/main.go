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
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/chakra/surfaces/internal/telemetry"
	"github.com/panyam/chakra/surfaces/presets"
	"github.com/panyam/chakra/surfaces/profiles"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// releaseVersion is set at link time by scripts/install.sh, which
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
			if err := checkConnectFlags(cmd.Flags(), v); err != nil {
				return err
			}
			if err := checkStopKey(v.GetString("stop-key")); err != nil {
				return err
			}
			return runChat(v)
		},
	}

	// Persistent so `agentchat exec` takes the same config, workspace and
	// store flags as the interactive modes.
	fl := root.PersistentFlags()
	fl.String("config", "", "path to agentchat JSON config")
	fl.String("profile", "", "a folder with config.json and workspace.json, such as examples/dogfood, or a name under ~/.chakra/profiles. Sessions go in ~/.chakra/profiles/<name>, or in $"+profiles.FolderEnv+". A flag wins over the profile")
	fl.StringSlice("url", nil, "MCP server URL (repeatable; used when no config)")
	fl.String("base-url", "http://localhost:1234/v1", "OpenAI-compatible endpoint (when no config)")
	fl.String("model", "", "model identifier (when no config)")
	fl.String("api-key-env", "", "env var holding the model API key")
	fl.String("instructions", "You are a helpful assistant with access to tools.", "system prompt (when no config)")
	fl.Int("max-steps", 0, "max model calls per turn. 0 takes the config's maxSteps, and without one there is no limit, or 250 under exec")
	fl.Int("max-tree-steps", 0, "cap total model steps across a turn's whole sub-agent tree (0 = unbounded)")
	fl.Int("max-tree-tokens", 0, "cap total tokens across a turn's whole sub-agent tree (0 = unbounded)")
	fl.Int("max-event-log", 100000, "cap the in-memory session event log to N entries, evicting the oldest (deep replay from --session-store keeps a persisted session lossless; 0 = unbounded)")
	fl.String("active", "", "override the active chat connection at startup (a name in the config's connections; default = the config's active)")
	fl.Bool("persist-config", false, "persist runtime picks (/provider, /approve, /compact-at) to a sibling <config>.local.json overlay, merged over the base config on the next start (needs --config)")
	fl.String("session-store", "", "session persistence backend: memory | sqlite://path.db | redis://host:port | postgres://user:pass@host:port/db (empty = off)")
	fl.String("connect", "", "attach to a running server, such as http://localhost:8090, instead of starting one in this process. Leaving doesn't stop the session")
	fl.String("token", "", "with --connect, the server's access token (AGENTCHAT_TOKEN keeps it out of the shell history)")
	fl.String("session", "", "the session to resume: with --connect one of the server's (empty = pick one, or a new one in plain mode), otherwise one in --session-store")
	fl.String("ui", "auto", "interface: auto (TUI when interactive) | tui (inline) | notebook (alt-screen, foldable cells) | plain")
	fl.String("pictures", "auto", "show images and diagrams in the terminal: auto (in Ghostty, Kitty and iTerm2 3.7) | on | off")
	fl.StringArray("draw", nil, "draw a kind of diagram with a command, such as dot='dot -Tpng {in} -o {out}' (repeatable). Without one, a Chrome on this machine draws mermaid and svg")
	fl.Int("notebook-max-lines", 20, "with --ui notebook, max rows the auto-growing prompt expands to")
	fl.String("stop-key", defaultStopKey, "with --ui tui or notebook, the key that stops the running turn, such as ctrl+x, alt+s or f2. The TUI also takes esc")
	fl.Int("context-window", 0, "model context window in tokens; enables a 'N% context left' gauge in the status line (0 = show token counts only)")
	fl.Bool("no-color", false, "disable color/ANSI styling on every surface (also honored via NO_COLOR / TERM=dumb)")
	fl.Int("offload-threshold", 0, "offload tool results at/over N bytes to a store, feeding the model a stub + read_tool_result (0 = off; see --blob-dir for where they go)")
	fl.String("blob-dir", "", "with --session-store, keep each session's images and big tool results in <dir>/<session id>/blobs (empty = a folder beside the sqlite file; with redis or postgres, images are stored inline and big results only in memory)")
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
	fl.String("preset", "", "how the agent behaves, over --config and --workspace-config: \"coding\", \"reviewer\" (can't edit), a folder under ~/.chakra/presets, or a path to one. \"a,b\" combines two, and \"a,-stuck\" leaves a part out")
	fl.String("exporter", "", "telemetry exporter: stdout | otlp | auto (empty = off)")
	fl.String("otlp-endpoint", "", "OTLP gRPC endpoint (default localhost:4317)")
	if err := v.BindPFlags(fl); err != nil {
		panic(err)
	}
	root.AddCommand(newExecCmd(v), newUpCmd(v), newDownCmd(v))
	return root, v
}

// appSetup is an App built from agentchat's flags, with what the caller
// needs beside it.
type appSetup struct {
	app   *host.App
	cfg   *host.Config
	store agent.RunStore
	close func()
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
	if err := useProfile(v); err != nil {
		return nil, err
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

	tel, err := telemetry.Setup(ctx,
		telemetry.WithServiceName("agentchat"),
		telemetry.WithExporter(v.GetString("exporter")),
		telemetry.WithOTLPEndpoint(v.GetString("otlp-endpoint")),
	)
	if err != nil {
		closeAll()
		return nil, err
	}
	closers = append(closers, func() { tel.Shutdown(context.Background()) })

	appOpts := surfaceOpts
	if persistConfig {
		appOpts = append(slices.Clip(appOpts), host.WithConfigOverlay(configPath))
	}
	sessionStore := v.GetString("session-store")
	st, err := surfaces.SessionStoreFromSpec(sessionStore, v.GetString("blob-dir"))
	if err != nil {
		closeAll()
		return nil, err
	}
	if threshold := v.GetInt("offload-threshold"); threshold > 0 {
		cfg.Offload = &host.OffloadConfig{ThresholdBytes: threshold}
	}
	preset, err := presets.Parse(v.GetString("preset"))
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("--preset: %w", err)
	}
	preset.Apply(cfg)
	// The flag is about this run, so it wins over a preset too.
	if n := v.GetInt("max-steps"); n > 0 {
		cfg.MaxSteps = n
	}
	wsCfg, err := workspaceConfig(v, preset)
	if err != nil {
		closeAll()
		return nil, err
	}
	if configure != nil {
		if err := configure(cfg); err != nil {
			closeAll()
			return nil, err
		}
	}
	app, err := surfaces.BuildApp(surfaces.AppSpec{
		Config:         cfg,
		Workspace:      wsCfg,
		RunStore:       st,
		Memory:         memorySpec(v, sessionStore),
		Compaction:     compaction(v),
		TracerProvider: tel.Tracer,
		MeterProvider:  tel.Meter,
		Logger:         tel.Logger,
		Options:        appOpts,
		Out:            out,
		In:             in,
	})
	if err != nil {
		closeAll()
		return nil, err
	}
	closers = append(closers, app.Close)
	return &appSetup{app: app, cfg: cfg, store: st, close: closeAll}, nil
}

// memorySpec reads the --memory flags, or returns nil without --memory.
func memorySpec(v *viper.Viper, sessionStore string) *surfaces.MemorySpec {
	if !v.GetBool("memory") {
		return nil
	}
	return &surfaces.MemorySpec{
		MemoryConfig: host.MemoryConfig{
			InjectSummary:   v.GetBool("memory-inject-summary"),
			SummaryMaxItems: v.GetInt("memory-summary-max-items"),
			SummaryMaxChars: v.GetInt("memory-summary-max-chars"),
			InjectRecall:    v.GetBool("memory-inject-recall"),
			RecallTopK:      v.GetInt("memory-recall-top-k"),
			RecallMinScore:  v.GetFloat64("memory-recall-min-score"),
			SessionScoped:   v.GetBool("memory-session-scoped"),
		},
		Embed: surfaces.EmbedSpec{
			Model:     v.GetString("memory-embed-model"),
			BaseURL:   v.GetString("memory-embed-url"),
			APIKeyEnv: v.GetString("memory-embed-api-key-env"),
			Dim:       v.GetInt("memory-embed-dim"),
		},
		SessionStore: sessionStore,
	}
}

// compaction reads the --compact flags, or returns nil without
// --compact-tokens.
func compaction(v *viper.Viper) *host.CompactionConfig {
	n := v.GetInt("compact-tokens")
	if n <= 0 {
		return nil
	}
	return &host.CompactionConfig{MaxTokens: n, KeepRecent: v.GetInt("compact-keep-recent")}
}

func runChat(v *viper.Viper) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if v.GetString("connect") != "" {
		return runConnected(ctx, v)
	}
	// The App prints nothing and reads nothing. The modes do both.
	setup, err := buildApp(ctx, v, []host.AppOption{host.WithElicitationUI(surfaceAnswers)}, nil, io.Discard, strings.NewReader(""))
	if err != nil {
		return err
	}
	defer setup.close()
	app, cfg, st := setup.app, setup.cfg, setup.store

	if session := v.GetString("session"); session != "" {
		if st == nil {
			return fmt.Errorf("agentchat: --session needs --session-store")
		}
		if err := app.AttachRun(ctx, session); err != nil {
			return err
		}
		fmt.Printf("agentchat: session %s\n", session)
	}

	session, stop := serveInProcess(app)
	defer stop()
	m, err := newModeRunner(ctx, v)
	if err != nil {
		return err
	}
	if m.mode == "plain" {
		fmt.Print(startupBanner(app, &cfg.Servers))
	}
	_, err = m.run(ctx, session, nil)
	return err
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
func workspaceConfig(v *viper.Viper, preset *presets.Preset) (surfaces.WorkspaceConfig, error) {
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
	err := preset.LoadWorkspace(&cfg, v.GetString("workspace-config"))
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
