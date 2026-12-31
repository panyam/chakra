package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/mcpkit/core"
)

// countingBlobs counts the blobs a turn puts in it.
type countingBlobs struct {
	agent.BlobStore
	puts atomic.Int32
}

func (c *countingBlobs) PutBlob(ctx context.Context, req agent.PutBlobRequest) (agent.PutBlobResponse, error) {
	c.puts.Add(1)
	return c.BlobStore.PutBlob(ctx, req)
}

// longExt offers one tool whose result is over any small offload threshold.
type longExt struct{ host.BaseExtension }

func (longExt) Name() string { return "long" }

func (longExt) Tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	err := agent.AddFunc(src, "long", "returns a long text", func(context.Context, struct{}) (string, error) {
		return strings.Repeat("line of output\n", 100), nil
	})
	return src, err
}

// #93. Every App agentweb builds takes its store from spec. An offloaded
// result has to go in the blobs of the store built from --session-store, which
// all sessions share, so a rehydrated or restarted session's stubs resolve.
func TestSpecOffloadsIntoTheSharedStore(t *testing.T) {
	st := &countingBlobs{BlobStore: store.NewInMemoryBlobStore()}
	o := appOptions{store: store.WithBlobs(store.NewInMemoryRunStore(), st)}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "long", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		chakratest.StubTurn{Text: "done"},
	)
	cfg := &host.Config{
		Model:   host.ModelConfig{BaseURL: "http://stub", Model: "stub"},
		Offload: &host.OffloadConfig{ThresholdBytes: 300},
	}
	app, err := surfaces.BuildApp(o.spec(cfg, host.WithProvider(stub), host.WithExtension(longExt{})))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if st.puts.Load() == 0 {
		t.Fatal("the offloaded result didn't reach the shared store")
	}
}
