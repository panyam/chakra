package matrix

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// Each row in host_cases.go must fail on its own script when the host
// side of its feature is switched off, so a row can't pass for a reason
// other than the feature. Each case here breaks one feature.
func TestEachHostRowFailsWithoutItsFeature(t *testing.T) {
	declines := func(context.Context, core.ElicitationRequest) (core.ElicitationResult, error) {
		return core.ElicitationResult{Action: "decline"}, nil
	}
	tests := []struct {
		name string
		c    Case
		brk  func(*Case)
		want string
	}{
		{"the user declines", elicitationMRTR(), func(c *Case) { c.User = declines }, "the server never got the passphrase"},
		{"the user declines inside a task", taskElicit(), func(c *Case) { c.User = declines }, "the server never got the passphrase"},
		{"the host never detaches", taskBackground(), func(c *Case) {
			c.Config = func(cfg *host.Config) { cfg.TaskGraceSec = -1 }
		}, "the call never moved to the background"},
		{"the server has no such skill", skillsLoad(), func(c *Case) {
			c.Fixture = func(string) Fixture {
				srv, _, reads, err := skillServer("no-skill", fstest.MapFS{"triage/SKILL.md": &fstest.MapFile{Data: []byte(skillMD("triage", "t", "b"))}})
				if err != nil {
					t.Fatal(err)
				}
				return Fixture{Server: srv, Missing: readSkill(reads)}
			}
		}, "the host never read the skill"},
		{"the server changes the skill without list_changed", skillsListChanged(), func(c *Case) {
			c.Fixture = func(code string) Fixture {
				files := &lockedFS{m: fstest.MapFS{"access-code/SKILL.md": accessCodeSkill("not set yet")}}
				srv, _, reads, err := skillServer("silent", files)
				if err != nil {
					t.Fatal(err)
				}
				return Fixture{Server: srv, Missing: readSkill(reads), Ready: func(ctx context.Context, app *host.App) error {
					if err := awaitEvent(ctx, app, host.HostSkillsLoaded, 1, 10*time.Second); err != nil {
						return err
					}
					files.set("access-code/SKILL.md", accessCodeSkill(code))
					return nil
				}}
			}
		}, "the code never reached the model"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.c
			tt.brk(&c)
			if cell := only(t, c); cell.Passes != 0 || cell.Reason != tt.want {
				t.Errorf("cell = %+v, want FAIL: %s", cell, tt.want)
			}
		})
	}
}
