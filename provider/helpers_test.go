package provider

import (
	"context"
	"testing"

	agent "github.com/panyam/chakra"
)

func floatPtr(f float64) *float64 { return &f }
func boolPtr(b bool) *bool        { return &b }

func lookSource(t *testing.T) agent.ToolSource {
	t.Helper()
	src := agent.NewFuncSource()
	if err := agent.AddFunc(src, "look", "looks", func(context.Context, struct{}) (string, error) { return "seen", nil }); err != nil {
		t.Fatal(err)
	}
	return src
}
