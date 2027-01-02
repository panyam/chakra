package memory

import (
	"context"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

func deskDocs(t *testing.T) Retriever {
	t.Helper()
	r, err := NewInMemoryRetriever("desk", []Document{
		{Source: "kettles.md", Text: "Refund a broken kettle in full.", Readers: []string{"maya", "omar"}},
		{Source: "maya.md", Text: "Maya's refund for the broken kettle: $34.", Readers: []string{"maya"}},
		{Source: "omar.md", Text: "Omar's refund for the broken toaster: $60.", Readers: []string{"omar"}},
		{Source: "acme.md", Text: "Acme's refund terms.", Readers: []string{"acme/maya"}},
		{Source: "hours.md", Text: "The refund desk opens at nine.", Readers: []string{Everyone}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func sources(t *testing.T, r Retriever, who *core.Claims, task string) []string {
	t.Helper()
	got, err := r.Retrieve(context.Background(), RetrievalQuery{Task: task, Principal: who})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range got {
		out = append(out, s.Source)
	}
	return out
}

// Two people ask one agent the same question over one store. The model sees
// only what each of them may read.
func TestTwoPeopleGetDifferentContextFromOneStore(t *testing.T) {
	docs := deskDocs(t)
	sent := func(user string) string {
		stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "done"})
		r, err := agent.NewRunner(agent.RunnerConfig{Provider: stub, StepStages: []agent.StepStage{NewRetrievalStage(RetrievalConfig{
			Retrievers: []Retriever{docs},
			Principal:  func(context.Context) *core.Claims { return &core.Claims{Subject: user} },
		})}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "What refund is due?"}}, nil); err != nil {
			t.Fatal(err)
		}
		return stub.Requests()[0].Messages[0].Text
	}
	maya, omar := sent("maya"), sent("omar")
	if !strings.Contains(maya, "$34") || strings.Contains(maya, "$60") {
		t.Errorf("maya's model saw:\n%s", maya)
	}
	if !strings.Contains(omar, "$60") || strings.Contains(omar, "$34") {
		t.Errorf("omar's model saw:\n%s", omar)
	}
}

func TestInMemoryRetrieverFiltersByReader(t *testing.T) {
	docs := deskDocs(t)
	for _, c := range []struct {
		name string
		who  *core.Claims
		want []string
	}{
		{"maya", &core.Claims{Subject: "maya"}, []string{"kettles.md", "maya.md", "hours.md"}},
		{"maya in another tenant", &core.Claims{Subject: "maya", Tenant: "acme"}, []string{"acme.md", "hours.md"}},
		{"someone not listed", &core.Claims{Subject: "priya"}, []string{"hours.md"}},
		{"claims with no subject", &core.Claims{}, []string{"hours.md"}},
		{"nobody signed in", nil, []string{"hours.md"}},
	} {
		if got := sources(t, docs, c.who, "refund"); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// The best match is one Omar can't read. It takes no budget from the one he
// can, and the trace doesn't mention it.
func TestAHiddenDocumentTakesNoBudget(t *testing.T) {
	docs, err := NewInMemoryRetriever("desk", []Document{
		{Source: "secret.md", Text: "broken kettle refund " + strings.Repeat("x", 80), Readers: []string{"maya"}},
		{Source: "open.md", Text: "refund " + strings.Repeat("y", 80), Readers: []string{"omar"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, events := retrieveRun(t, RetrievalConfig{
		Retrievers: []Retriever{docs}, Budget: 35,
		Principal: func(context.Context) *core.Claims { return &core.Claims{Subject: "omar"} },
	}, agent.Message{Role: agent.RoleUser, Text: "broken kettle refund"})
	got := retrievals(events)[0]
	if len(got.Injected) != 1 || got.Injected[0].Source != "open.md" || len(got.Dropped) != 0 {
		t.Errorf("injected %+v, dropped %+v, want only open.md injected", got.Injected, got.Dropped)
	}
}

func TestInMemoryRetrieverScoresBySharedWords(t *testing.T) {
	got, err := deskDocs(t).Retrieve(context.Background(), RetrievalQuery{Task: "Broken KETTLE?", Principal: &core.Claims{Subject: "omar"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Source != "kettles.md" || got[0].Score != 1 || got[1].Source != "omar.md" || got[1].Score != 0.5 {
		t.Errorf("got %+v, want kettles.md at 1 and omar.md at 0.5", got)
	}
}

func TestInMemoryRetrieverRefusesADocumentWithNoReaders(t *testing.T) {
	for _, readers := range [][]string{nil, {}, {""}, {"maya", ""}} {
		_, err := NewInMemoryRetriever("desk", []Document{{Source: "salaries.md", Text: "x", Readers: readers}})
		if err == nil || !strings.Contains(err.Error(), "salaries.md") {
			t.Errorf("readers %q: error %v, want one naming salaries.md", readers, err)
		}
	}
}
