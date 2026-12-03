package support

import "testing"

func TestRefusesParallelCases(t *testing.T) {
	if err := Agent().CheckPar(4); err == nil {
		t.Error("CheckPar(4) passed: the cases share one state")
	}
}
