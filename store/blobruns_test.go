package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

func TestBlobRunStoreKeepsTheRunStoreContracts(t *testing.T) {
	newStore := func() agent.RunStore { return WithBlobs(NewInMemoryRunStore(), NewInMemoryBlobStore()) }
	t.Run("labels", func(t *testing.T) { chakratest.CheckRunStoreLabels(t, newStore()) })
	t.Run("delete", func(t *testing.T) { chakratest.CheckRunDeleter(t, newStore()) })
	t.Run("reader", func(t *testing.T) { chakratest.CheckRunReader(t, newStore()) })
	t.Run("scoped", func(t *testing.T) {
		chakratest.CheckRunReader(t, Scoped(newStore(), map[string]string{"owner": "u1"}))
	})
}

var (
	pngBytes = "\x89PNG" + strings.Repeat("\x00\x01", 500)
	png64    = base64.StdEncoding.EncodeToString([]byte(pngBytes))
	pdf64    = base64.StdEncoding.EncodeToString([]byte("%PDF-1.7"))
)

// shot is a turn whose tool returned a picture and a PDF: the message the
// model reads, and the tool-end event.
func shot() (agent.Message, agent.Event) {
	res := &core.ToolResult{Content: []core.Content{
		{Type: "text", Text: "here"},
		{Type: "image", MimeType: "image/png", Data: png64},
		{Type: "resource", Resource: &core.ResourceContent{URI: "file:///a.pdf", MimeType: "application/pdf", Blob: pdf64}},
	}}
	return agent.Message{ID: "m1", Role: agent.RoleTool, Text: "here", Parts: []agent.Part{{Type: agent.PartImage, MimeType: "image/png", Data: png64}}},
		agent.Event{Kind: agent.EventToolEnd, ToolResult: res}
}

type blobRig struct {
	*BlobRunStore
	inner *InMemoryRunStore
	run   string
}

func newBlobRig(t *testing.T) blobRig {
	t.Helper()
	inner := NewInMemoryRunStore()
	r := blobRig{BlobRunStore: WithBlobs(inner, NewInMemoryBlobStore()), inner: inner, run: "r1"}
	ctx := context.Background()
	if _, err := r.CreateRun(ctx, agent.CreateRunRequest{RunID: r.run}); err != nil {
		t.Fatal(err)
	}
	msg, ev := shot()
	if resp, err := r.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: r.run, Messages: []agent.Message{msg}}); err != nil || !resp.Found {
		t.Fatal(resp, err)
	}
	if resp, err := r.AppendEvents(ctx, agent.AppendEventsRequest{RunID: r.run, Events: []agent.Event{ev}}); err != nil || !resp.Found {
		t.Fatal(resp, err)
	}
	return r
}

func load(t *testing.T, s agent.RunStore, run string) agent.Run {
	t.Helper()
	resp, err := s.LoadRun(context.Background(), agent.LoadRunRequest{RunID: run})
	if err != nil || !resp.Found {
		t.Fatalf("LoadRun(%s) = %v, %v", run, resp.Found, err)
	}
	return resp.Run
}

func hasBlob(t *testing.T, s *BlobRunStore, run, content string) bool {
	t.Helper()
	resp, err := s.Blobs().GetBlob(context.Background(), agent.GetBlobRequest{RunID: run, Hash: agent.BlobHash([]byte(content))})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Found {
		resp.Body.Close()
	}
	return resp.Found
}

func TestBlobRunStoreMovesMediaOutAndBack(t *testing.T) {
	r := newBlobRig(t)
	stored, err := json.Marshal(load(t, r.inner, r.run))
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{png64, pdf64} {
		if strings.Contains(string(stored), data) {
			t.Errorf("the run store has base64: %.80s", data)
		}
	}
	if n := strings.Count(string(stored), agent.BlobHash([]byte(pngBytes))); n != 2 {
		t.Errorf("the run refers to the picture %d times, want 2", n)
	}

	msg, ev := shot()
	run := load(t, r, r.run)
	run.Messages[0].Timestamp = msg.Timestamp
	if !reflect.DeepEqual(run.Messages[0], msg) {
		t.Errorf("message = %+v", run.Messages[0])
	}
	if !reflect.DeepEqual(run.Events[0], ev) {
		t.Errorf("event = %+v", run.Events[0])
	}
}

// The host keeps using the slices it appended, so the store can't write to
// them.
func TestBlobRunStoreLeavesTheCallersValuesAlone(t *testing.T) {
	r := newBlobRig(t)
	msg, ev := shot()
	msgs, events := []agent.Message{msg}, []agent.Event{ev}
	ctx := context.Background()
	if _, err := r.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: r.run, Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.AppendEvents(ctx, agent.AppendEventsRequest{RunID: r.run, Events: events}); err != nil {
		t.Fatal(err)
	}
	wantMsg, wantEv := shot()
	if !reflect.DeepEqual(msgs[0], wantMsg) || !reflect.DeepEqual(events[0], wantEv) {
		t.Errorf("an append changed its argument: %+v %+v", msgs[0], events[0])
	}
}

func TestBlobRunStoreForkOutlivesItsSource(t *testing.T) {
	ctx := context.Background()
	for _, id := range []string{"", "named"} {
		r := newBlobRig(t)
		fork, err := r.ForkRun(ctx, agent.ForkRunRequest{RunID: r.run, NewRunID: id})
		if err != nil || !fork.Created {
			t.Fatalf("ForkRun = %+v, %v", fork, err)
		}
		if _, err := r.DeleteRun(ctx, agent.DeleteRunRequest{RunID: r.run}); err != nil {
			t.Fatal(err)
		}
		if hasBlob(t, r.BlobRunStore, r.run, pngBytes) {
			t.Error("the deleted run still has its picture")
		}
		if got := load(t, r, fork.RunID).Messages[0].Parts; len(got) != 1 || got[0].Data != png64 {
			t.Errorf("the fork lost the picture: %+v", got)
		}
	}
}

func TestBlobRunStoreForkOntoATakenIDCopiesNothing(t *testing.T) {
	ctx := context.Background()
	r := newBlobRig(t)
	if _, err := r.CreateRun(ctx, agent.CreateRunRequest{RunID: "taken"}); err != nil {
		t.Fatal(err)
	}
	fork, err := r.ForkRun(ctx, agent.ForkRunRequest{RunID: r.run, NewRunID: "taken"})
	if err != nil || fork.Created || !fork.Found {
		t.Fatalf("ForkRun = %+v, %v", fork, err)
	}
	if hasBlob(t, r.BlobRunStore, "taken", pngBytes) {
		t.Error("another run got the source's picture")
	}
}

func TestBlobRunStoreMissingBlobIsANote(t *testing.T) {
	ctx := context.Background()
	r := newBlobRig(t)
	if _, err := r.Blobs().DeleteBlobs(ctx, agent.DeleteBlobsRequest{RunID: r.run}); err != nil {
		t.Fatal(err)
	}
	run := load(t, r, r.run)
	if m := run.Messages[0]; len(m.Parts) != 0 || m.Text != "here\n[image/png: its stored file is missing]" {
		t.Errorf("message = %+v", m)
	}
	c := run.Events[0].ToolResult.Content
	if c[1].Type != "text" || !strings.Contains(c[1].Text, "image/png: its stored file is missing") {
		t.Errorf("picture = %+v", c[1])
	}
	if c[2].Resource.Blob != "" || !strings.Contains(c[2].Resource.Text, "missing") {
		t.Errorf("file = %+v", c[2].Resource)
	}
}

func TestBlobRunStoreReadsInlineRuns(t *testing.T) {
	ctx := context.Background()
	inner := NewInMemoryRunStore()
	if _, err := inner.CreateRun(ctx, agent.CreateRunRequest{RunID: "old"}); err != nil {
		t.Fatal(err)
	}
	msg, _ := shot()
	if _, err := inner.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: "old", Messages: []agent.Message{msg}}); err != nil {
		t.Fatal(err)
	}
	if got := load(t, WithBlobs(inner, NewInMemoryBlobStore()), "old").Messages[0].Parts[0].Data; got != png64 {
		t.Errorf("data = %.40q", got)
	}
}

func TestBlobRunStoreLeavesOddDataInline(t *testing.T) {
	ctx := context.Background()
	r := newBlobRig(t)
	odd := []string{"not base64!", strings.TrimRight(pdf64, "=") + "\n"}
	for _, data := range odd {
		if _, err := r.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: r.run, Messages: []agent.Message{{Role: agent.RoleTool, Parts: []agent.Part{{Type: agent.PartImage, Data: data}}}}}); err != nil {
			t.Fatal(err)
		}
	}
	for i, m := range load(t, r, r.run).Messages[1:] {
		if m.Parts[0].Data != odd[i] {
			t.Errorf("data = %q, want %q", m.Parts[0].Data, odd[i])
		}
	}
}

func TestBlobRunStoreUnknownRunKeepsNoBlobs(t *testing.T) {
	r := newBlobRig(t)
	msg, _ := shot()
	resp, err := r.AppendMessages(context.Background(), agent.AppendMessagesRequest{RunID: "gone", Messages: []agent.Message{msg}})
	if err != nil || resp.Found {
		t.Fatalf("AppendMessages = %+v, %v", resp, err)
	}
	if hasBlob(t, r.BlobRunStore, "gone", pngBytes) {
		t.Error("a run that doesn't exist kept a blob")
	}
}

type failingBlobs struct{ agent.BlobStore }

var errFull = errors.New("disk full")

func (failingBlobs) PutBlob(context.Context, agent.PutBlobRequest) (agent.PutBlobResponse, error) {
	return agent.PutBlobResponse{}, errFull
}

func TestBlobRunStoreFailedPutAppendsNothing(t *testing.T) {
	ctx := context.Background()
	inner := NewInMemoryRunStore()
	s := WithBlobs(inner, failingBlobs{NewInMemoryBlobStore()})
	if _, err := s.CreateRun(ctx, agent.CreateRunRequest{RunID: "r"}); err != nil {
		t.Fatal(err)
	}
	msg, _ := shot()
	if _, err := s.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: "r", Messages: []agent.Message{msg}}); !errors.Is(err, errFull) {
		t.Fatalf("err = %v", err)
	}
	if n := len(load(t, inner, "r").Messages); n != 0 {
		t.Errorf("%d messages were stored without their picture", n)
	}
}
