package eval

import (
	"testing"

	"github.com/panyam/chakra/chakratest"
)

func TestLabelNamesTheDetailThenEachEscalation(t *testing.T) {
	stub := chakratest.NewStubProvider()
	if l := (Model{Provider: stub, Name: "scripted"}).Label(); l != "scripted" {
		t.Errorf("Label = %q, want the bare name", l)
	}
	m := Model{Name: "small", Detail: "gpt-5.4-mini, effort low", Escalations: []Model{{Name: "big", Detail: "gpt-5.5"}}}
	if l, want := m.Label(), "small (gpt-5.4-mini, effort low), then big (gpt-5.5)"; l != want {
		t.Errorf("Label = %q, want %q", l, want)
	}
}
