package surfaces

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"gorm.io/driver/postgres"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/agentsmd"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/chakra/store"
	gormstore "github.com/panyam/chakra/store/gorm"
	"github.com/panyam/mcpkit/core"
)

// AppSpec is everything BuildApp needs to make a session's App. agentchat,
// agentweb and the coding agent each fill one from their own flags, so the
// same config and workspace give the same App in all three (#705). Only
// Config is required.
type AppSpec struct {
	// Config is the loaded host config. BuildApp changes it, so load a new
	// one for each App.
	Config *host.Config

	// Active and Model override the config's active connection and that
	// connection's model. A name the config doesn't have is an error.
	Active string
	Model  string

	// Workspace is the file tools, exec, language servers and the rest.
	// With no Roots it adds nothing. BuildApp sets its Offloading.
	Workspace WorkspaceConfig

	// Outside answers a call that reaches outside the workspace when the
	// config's approval.outside is empty. It takes the same values. It applies
	// only to a workspace with the shell tool. Without a shell, "allow" would
	// open files that no other tool can read. Empty adds no answer.
	Outside string

	// Instructions names the agentsmd preset that loads AGENTS.md and the
	// like, over Workspace's choice. "off" loads none, and empty keeps
	// Workspace's.
	Instructions string

	// RunStore persists the session's turns, and its blobs hold the images
	// and offloaded tool results (SessionStoreFromSpec). Apps in one process
	// can share it. Nil keeps the session in the App's memory.
	RunStore agent.RunStore

	// Memory turns on working memory, over the config's own memory block.
	Memory *MemorySpec

	// Compaction replaces the config's compaction block when set.
	Compaction *host.CompactionConfig

	// TracerProvider, MeterProvider and Logger are the process's telemetry.
	// Nil leaves the host's defaults.
	TracerProvider core.TracerProvider
	MeterProvider  core.MeterProvider
	Logger         *slog.Logger

	// Options are the surface's own: its observers, its provider, and who
	// answers asks. They come after BuildApp's, so an extension here runs
	// after the workspace's.
	Options []host.AppOption

	// Out and In are the host's terminal. Nil means a surface with none:
	// output is dropped and input is empty.
	Out io.Writer
	In  io.Reader
}

// MemorySpec turns on working memory.
type MemorySpec struct {
	host.MemoryConfig

	// Store holds the notes. Several Apps can share one, and then
	// SessionScoped keeps their notes apart. Nil builds one per App with
	// MemoryStore.
	Store agent.MemoryStore

	// Embed picks the embedding model that ranks recall by meaning. With no
	// Model here and no embedder in the config, recall matches substrings.
	Embed EmbedSpec

	// SessionStore is the --session-store spec. A postgres one keeps
	// embedded notes there. Any other keeps them in memory.
	SessionStore string
}

// EmbedSpec names an OpenAI-compatible embeddings endpoint.
type EmbedSpec struct {
	Model     string
	BaseURL   string
	APIKeyEnv string
	// Dim is the vector width, which a postgres store needs.
	Dim int
}

// BuildApp makes the App spec describes. Somebody watches these sessions and can
// cancel a turn, so a config with no maxSteps gets no step limit here, and the
// stuck detector tells a model that repeats itself. A caller that nobody watches
// sets MaxSteps first, as agentchat exec does.
func BuildApp(spec AppSpec) (*host.App, error) {
	cfg := spec.Config
	if cfg == nil {
		return nil, fmt.Errorf("surfaces: AppSpec.Config is required")
	}
	if err := selectModel(cfg, spec.Active, spec.Model); err != nil {
		return nil, err
	}
	if cfg.MaxSteps == 0 {
		cfg.MaxSteps = -1
		if cfg.Stuck == nil {
			cfg.Stuck = &host.StuckDetectorConfig{IgnoreTimings: true}
		}
	}

	// "anthropic" connections go through Anthropic's SDK, which caches
	// prompts (#274).
	opts := []host.AppOption{host.WithConnectionTypes(ConnectionTypes())}
	if spec.TracerProvider != nil {
		opts = append(opts, host.WithTracerProvider(spec.TracerProvider))
	}
	if spec.MeterProvider != nil {
		opts = append(opts, host.WithMeterProvider(spec.MeterProvider))
	}
	if spec.Logger != nil {
		opts = append(opts, host.WithLogger(spec.Logger))
	}
	if spec.RunStore != nil {
		opts = append(opts, host.WithRunStore(spec.RunStore))
	}
	if spec.Compaction != nil {
		cfg.Compaction = spec.Compaction
	}
	if m := spec.Memory; m != nil {
		mem := m.MemoryConfig
		cfg.Memory = &mem
		st := m.Store
		if st == nil {
			var err error
			if st, err = MemoryStore(*m, cfg, spec.TracerProvider); err != nil {
				return nil, err
			}
		}
		if st != nil {
			opts = append(opts, host.WithMemoryStore(st))
		}
	}

	ws := spec.Workspace
	if err := selectInstructions(&ws, spec.Instructions); err != nil {
		return nil, err
	}
	// exec's output view depends on whether the config offloads.
	ws.Offloading = cfg.Offload != nil
	if cfg.Team != nil && len(ws.Practices)+len(ws.PracticeSet) > 0 {
		return nil, fmt.Errorf("practices don't run in a config with a team, so remove one of them")
	}
	exts, err := WorkspaceExtensions(ws)
	if err != nil {
		return nil, err
	}
	skillDirs, err := WorkspaceSkillDirs(ws)
	if err != nil {
		return nil, err
	}
	if spec.Outside != "" && ws.Exec != nil && ws.Exec.Shell != nil && cfg.Team == nil && (cfg.Approval == nil || cfg.Approval.Outside == "") {
		// An Approval block here would also turn on the permission gate, so
		// this is a policy of its own.
		dec, err := host.OutsideDecider(spec.Outside)
		if err != nil {
			return nil, err
		}
		opts = append(opts, host.WithPolicy(host.PolicyConfig{Decider: dec}))
	}
	opts = append(opts, host.WithExtension(exts...), host.WithSkillDirs(skillDirs...), host.WithRoots(ws.Roots...))

	out, in := spec.Out, spec.In
	if out == nil {
		out = io.Discard
	}
	if in == nil {
		in = strings.NewReader("")
	}
	return host.NewApp(cfg, out, in, append(opts, spec.Options...)...)
}

// selectModel applies AppSpec.Active and Model to cfg.
func selectModel(cfg *host.Config, active, model string) error {
	if active != "" {
		if cfg.Connections == nil {
			return fmt.Errorf("--active %q: the config has no connections", active)
		}
		if _, ok := cfg.Connections.Connections[active]; !ok {
			return fmt.Errorf("--active %q: no such connection in the config", active)
		}
		cfg.Connections.Active = active
	}
	if model == "" {
		return nil
	}
	if cfg.Connections == nil {
		cfg.Model.Model = model
		return nil
	}
	conn := cfg.Connections.Connections[cfg.Connections.Active]
	conn.Model = model
	cfg.Connections.Connections[cfg.Connections.Active] = conn
	return nil
}

func selectInstructions(ws *WorkspaceConfig, name string) error {
	switch name {
	case "":
	case "off":
		ws.NoInstructions = true
	default:
		p, err := agentsmd.Preset(name)
		if err != nil {
			return err
		}
		ws.Instructions, ws.NoInstructions = &p, false
	}
	return nil
}

// MemoryStore builds the store m asks for, or nil for the host's in-memory
// substring store. m.Embed.Model picks the embedder first, then cfg's
// embedder connection. With an embedder, a postgres m.SessionStore keeps the
// notes in pgvector, and they survive a restart. Any other SessionStore has
// no vector index, so the notes are in memory and ranked by brute force.
func MemoryStore(m MemorySpec, cfg *host.Config, tp core.TracerProvider) (agent.MemoryStore, error) {
	embedder, dim, err := resolveEmbedder(m.Embed, cfg, tp)
	if err != nil || embedder == nil {
		return nil, err
	}
	if isPostgres(m.SessionStore) {
		db, err := openGormDB(postgres.Open(m.SessionStore))
		if err != nil {
			return nil, err
		}
		return gormstore.NewSemanticMemoryStore(db, embedder, gormstore.WithVectorDimensions(dim))
	}
	return store.NewInMemorySemanticStore(embedder, store.WithSemanticTracerProvider(tp))
}

func resolveEmbedder(e EmbedSpec, cfg *host.Config, tp core.TracerProvider) (agent.Embedder, int, error) {
	if e.Model != "" {
		embedder, err := provider.NewOpenAIEmbedder(provider.OpenAIEmbedderConfig{
			BaseURL:        e.BaseURL,
			Model:          e.Model,
			APIKey:         os.Getenv(e.APIKeyEnv),
			TracerProvider: tp,
		})
		return embedder, e.Dim, err
	}
	if cfg.Connections != nil {
		if conn, ok := cfg.Connections.EmbedderConnection(); ok {
			embedder, err := host.BuildEmbedder(conn, tp)
			return embedder, conn.Dim, err
		}
	}
	return nil, 0, nil
}

func isPostgres(spec string) bool {
	return strings.HasPrefix(spec, "postgres://") || strings.HasPrefix(spec, "postgresql://")
}
