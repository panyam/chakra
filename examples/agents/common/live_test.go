package common

import (
	"context"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
)

// Climb puts the model it runs on in the ladder's ctx, so a ladder can shape
// its steps to what the model's provider sends.
func TestClimbGivesTheLadderItsModel(t *testing.T) {
	stub := chakratest.NewStubProvider()
	var got eval.Model
	var ok bool
	a := Agent{Name: "probe", Ladder: func(ctx context.Context) (l eval.Ladder, stop func(), err error) {
		got, ok = ModelOf(ctx)
		return eval.Ladder{}, func() {}, nil
	}}
	if _, err := Climb(context.Background(), a, eval.Model{Provider: stub, Name: "stub"}, nil); err != nil {
		t.Fatal(err)
	}
	if !ok || got.Name != "stub" || got.Provider != agent.Provider(stub) {
		t.Errorf("ModelOf = %+v, %v; want the stub model", got, ok)
	}
}
