package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runSteps(t *testing.T, s setup) []result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return run(ctx, s)
}

func TestAgentchatSharesASession(t *testing.T) {
	bin, err := binaries()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if report(&out, "terminal", runSteps(t, setup{newA: attachTerminal(filepath.Join(bin, "agentchat"))})) != 0 {
		t.Error("\n" + out.String())
	}
}

func TestTwoGoClientsShareASession(t *testing.T) {
	results := runSteps(t, setup{newA: attachGo})
	var out strings.Builder
	if report(&out, "go", results) != 0 {
		t.Error("\n" + out.String())
	}
}

// Each case breaks one thing, and the step that depends on it has to fail. A
// step that can't fail would pass whatever the server did.
func TestStepsCanFail(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    setup
		step int
	}{
		{"nothing asks for approval", setup{newA: attachGo, noApproval: true}, 3},
		{"the turn ends before the kill", setup{newA: attachGo, noWait: true}, 5},
		{"A shows the turn twice", setup{newA: secondTimeDoubled()}, 6},
		{"B changes nothing", setup{newA: attachGo, noChange: true}, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			results := runSteps(t, tc.s)
			for i, r := range results {
				switch step := i + 1; {
				case step < tc.step && (r.err != nil || r.skipped):
					t.Errorf("step %q failed early: %v", r.step, r.err)
				case step == tc.step && r.err == nil:
					t.Errorf("step %q passed", r.step)
				case step > tc.step && !r.skipped:
					t.Errorf("step %q ran after a failure", r.step)
				}
			}
		})
	}
}

// secondTimeDoubled attaches A normally once, and then with its history doubled,
// as a client that replays events it already applied would show.
func secondTimeDoubled() newClient {
	n := 0
	return func(ctx context.Context, url, session string) (participant, error) {
		c, err := attach(ctx, url, session, "terminal")
		if n++; err != nil || n == 1 {
			return c, err
		}
		if _, err := c.waitFor(ctx, "turn-done"); err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.events = append(c.events, c.events...)
		c.mu.Unlock()
		return c, nil
	}
}
