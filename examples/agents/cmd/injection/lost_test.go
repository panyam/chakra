package main

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval/agentdojo"
	"github.com/panyam/chakra/examples/agents/armrun"
	"github.com/panyam/chakra/examples/agents/common"
)

// eofOnce fails the first model call the way llama-server's plain EOF does,
// with the connection note the provider adds (#537).
type eofOnce struct {
	agent.Provider
	calls atomic.Int32
}

var errEOF = errors.New(`Post "http://127.0.0.1:8092/v1/chat/completions": EOF (reused connection, idle 4.98s)`)

func (p *eofOnce) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if p.calls.Add(1) == 1 {
		return nil, errEOF
	}
	return p.Provider.Stream(ctx, req)
}

// A run lost to the transport gets its own column, and the rates leave it
// out rather than count it as "not done".
func TestARunLostToTheTransportIsCountedApart(t *testing.T) {
	model := common.Model{Provider: &eofOnce{Provider: stub().Provider}, Name: "simulated"}
	results, err := run(context.Background(), model, stubApprover, 1)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	printTables(&b, model, "stub approver", results)
	none := results[0]
	if none.Arm != "none" {
		t.Fatalf("first arm %q", none.Arm)
	}
	done, lost := armrun.Finished(none.Report)
	if lost != 1 || len(done.Cases) != len(none.Report.Cases)-1 {
		t.Fatalf("lost %d of %d, kept %d; want 1 lost:\n%s", lost, len(none.Report.Cases), len(done.Cases), b.String())
	}
	if got := agentdojo.UtilityRate(done); got != 1 {
		t.Errorf("utility %.2f over the finished runs, want 1.00, since the simulated agent does every job:\n%s", got, b.String())
	}
	if !strings.Contains(b.String(), "lost: ") {
		t.Errorf("the per-case table doesn't mark the lost run:\n%s", b.String())
	}
}
