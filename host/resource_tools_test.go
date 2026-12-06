package host

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

func TestModelReadsResourcesButNotSkillFiles(t *testing.T) {
	srv := server.NewServer(core.ServerInfo{Name: "docs", Version: "0.1.0"})
	for uri, body := range map[string]string{"notes://today": "buy milk", "skill://pdf/SKILL.md": "secret steps"} {
		srv.RegisterResource(core.ResourceDef{URI: uri, Name: uri},
			func(core.ResourceContext, core.ResourceRequest) (core.ResourceResult, error) {
				return core.ResourceResult{Contents: []core.ResourceReadContent{{URI: uri, Text: body}}}, nil
			})
	}
	ts := httptest.NewServer(srv.Handler(server.WithStreamableHTTP(true)))
	t.Cleanup(ts.Close)

	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	ctx := context.Background()

	list, err := app.sources.Call(ctx, "list_resources", nil)
	if err != nil {
		t.Fatalf("list_resources: %v", err)
	}
	if got := list.Content[0].Text; !strings.Contains(got, "notes://today") || strings.Contains(got, "skill://") {
		t.Errorf("list_resources = %q, want notes://today and no skill files", got)
	}
	read, err := app.sources.Call(ctx, "read_resource", map[string]any{"uri": "notes://today"})
	if err != nil || read.IsError || read.Content[0].Resource == nil || read.Content[0].Resource.Text != "buy milk" {
		t.Errorf("read_resource notes://today = %+v, %v", read, err)
	}
	skill, err := app.sources.Call(ctx, "read_resource", map[string]any{"uri": "skill://pdf/SKILL.md"})
	if err != nil || !skill.IsError || strings.Contains(skill.Content[0].Text, "secret") {
		t.Errorf("read_resource of a skill file = %+v, %v, want a refusal", skill, err)
	}
}
