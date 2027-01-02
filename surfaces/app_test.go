package surfaces

import (
	"testing"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
	"github.com/panyam/chakra/surfaces/internal/surfacestest"
)

func fixtureSpec(t *testing.T, f *surfacestest.Fixture) AppSpec {
	t.Helper()
	cfg, err := host.LoadConfig(f.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	ws := WorkspaceConfig{Roots: []string{f.Root}, CheckpointStore: t.TempDir()}
	if err := ws.LoadFile(f.WorkspacePath()); err != nil {
		t.Fatal(err)
	}
	return AppSpec{Config: cfg, Workspace: ws}
}

func TestBuildApp(t *testing.T) {
	f := surfacestest.NewFixture(t)
	for _, tc := range []struct {
		name string
		edit func(*AppSpec)
		want func(*surfacestest.Built)
	}{
		{"as configured", func(*AppSpec) {}, func(*surfacestest.Built) {}},
		{"instructions off", func(s *AppSpec) { s.Instructions = "off" }, func(b *surfacestest.Built) {
			b.Prompt = []string{"config", "skills"}
		}},
		{"no offloading", func(s *AppSpec) { s.Config.Offload = nil }, func(b *surfacestest.Built) {
			b.Offloaded = false
			b.Tools = without(b.Tools, "read_tool_result")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := fixtureSpec(t, f)
			tc.edit(&spec)
			app, err := BuildApp(spec)
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			want := surfacestest.Want()
			tc.want(&want)
			surfacestest.Check(t, f.Probe(t, app), want)
		})
	}
}

func without(list []string, drop string) []string {
	var out []string
	for _, s := range list {
		if s != drop {
			out = append(out, s)
		}
	}
	return out
}

func TestBuildAppMemoryAddsItsTools(t *testing.T) {
	f := surfacestest.NewFixture(t)
	spec := fixtureSpec(t, f)
	spec.Memory = &MemorySpec{}
	app, err := BuildApp(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	got := f.Probe(t, app)
	for _, name := range []string{"remember", "recall", "forget"} {
		if len(without(got.Tools, name)) == len(got.Tools) {
			t.Errorf("no %s tool in %v", name, got.Tools)
		}
	}
}

func TestMemoryStorePicksItsEmbedder(t *testing.T) {
	conns := &host.Config{Connections: &host.ConnectionsConfig{
		Embedder:    "vec",
		Connections: map[string]host.ConnectionConfig{"vec": {BaseURL: "http://127.0.0.1:1/v1", Model: "e"}},
	}}
	for _, tc := range []struct {
		name     string
		m        MemorySpec
		cfg      *host.Config
		semantic bool
	}{
		{"none", MemorySpec{}, &host.Config{}, false},
		{"flag", MemorySpec{Embed: EmbedSpec{Model: "e", BaseURL: "http://127.0.0.1:1/v1"}}, &host.Config{}, true},
		{"config", MemorySpec{}, conns, true},
		{"sqlite has no vectors", MemorySpec{SessionStore: "sqlite://x.db"}, conns, true},
	} {
		st, err := MemoryStore(tc.m, tc.cfg, nil)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		_, semantic := st.(*store.InMemorySemanticStore)
		if semantic != tc.semantic {
			t.Errorf("%s: store is %T, semantic want %v", tc.name, st, tc.semantic)
		}
	}
}

func TestBuildAppNamesWhatIsMissing(t *testing.T) {
	if _, err := BuildApp(AppSpec{}); err == nil {
		t.Error("no config was accepted")
	}
	f := surfacestest.NewFixture(t)
	spec := fixtureSpec(t, f)
	spec.Active = "three"
	if _, err := BuildApp(spec); err == nil {
		t.Error("an unknown connection was accepted")
	}
}

// Somebody watches a session that a surface builds, so it has no step limit
// unless the config sets one. The stuck detector is its guard.
func TestASessionHasNoStepLimitUnlessTheConfigSetsOne(t *testing.T) {
	for _, c := range []struct {
		set, steps int
		stuck      bool
	}{
		{0, -1, true},
		{40, 40, false},
	} {
		cfg := &host.Config{MaxSteps: c.set, Model: host.ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "m"}}
		app, err := BuildApp(AppSpec{Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		app.Close()
		if cfg.MaxSteps != c.steps || (cfg.Stuck != nil) != c.stuck {
			t.Errorf("maxSteps %d gives %d, stuck %v, want %d and %v", c.set, cfg.MaxSteps, cfg.Stuck, c.steps, c.stuck)
		}
	}
}
