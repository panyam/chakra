package main

import (
	"encoding/json"
	"runtime/debug"
	"testing"
	"time"
)

// fixClock makes the run start at t0 and every later reading t0+after, so
// a test can read exact durations and timestamps.
func fixClock(t *testing.T, t0 time.Time, after time.Duration) {
	t.Helper()
	first := true
	old := now
	now = func() time.Time {
		if first {
			first = false
			return t0
		}
		return t0.Add(after)
	}
	t.Cleanup(func() { now = old })
}

// Every --json frame carries the time it was written, so a driver can time
// the steps between them (#335).
func TestExecFramesCarryATimestamp(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	fixClock(t, t0, 1500*time.Millisecond)
	srv := fakeModel(t, modelReply{text: "done"})
	out, _, code := runExecCmd(t, srv, "", "-p", "hi", "--approve", "read-only-auto", "--json")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, f := range frames(t, out) {
		var withTS struct {
			TS string `json:"ts"`
		}
		if err := json.Unmarshal(f.raw, &withTS); err != nil {
			t.Fatal(err)
		}
		if withTS.TS != "2026-11-30T09:00:01.500Z" {
			t.Errorf("%s frame: ts = %q, want the time it was written", f.Kind, withTS.TS)
		}
	}
}

// The summary says how long the run took, so a replayed transcript can
// recover it (#335).
func TestExecSummaryHasTheRunDuration(t *testing.T) {
	fixClock(t, time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC), 1500*time.Millisecond)
	srv := fakeModel(t, modelReply{text: "done"})
	out, _, _ := runExecCmd(t, srv, "", "-p", "hi", "--approve", "read-only-auto", "--json")
	if got := lastSummary(t, out).DurationMs; got != 1500 {
		t.Errorf("durationMs = %d, want 1500", got)
	}
}

// The run-start frame names the agentchat that ran, so a run record can say
// which chakra it came from (#335).
func TestExecRunStartNamesTheVersion(t *testing.T) {
	srv := fakeModel(t, modelReply{text: "done"})
	out, _, _ := runExecCmd(t, srv, "", "-p", "hi", "--approve", "read-only-auto", "--json")
	fs := frames(t, out)
	var start struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(fs[0].Payload, &start); err != nil {
		t.Fatal(err)
	}
	if start.Version == "" || start.Version != agentchatVersion() {
		t.Errorf("run-start version = %q, want %q", start.Version, agentchatVersion())
	}
}

// --version reads the build: the module version when installed at a tag,
// else the commit, marked dirty when the tree had changes (#335).
func TestVersionComesFromTheBuild(t *testing.T) {
	setting := func(kv ...string) []debug.BuildSetting {
		var out []debug.BuildSetting
		for i := 0; i < len(kv); i += 2 {
			out = append(out, debug.BuildSetting{Key: kv[i], Value: kv[i+1]})
		}
		return out
	}
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"installed at a tag", &debug.BuildInfo{Main: debug.Module{Version: "v0.4.1"}}, "v0.4.1"},
		{"built from a clean checkout", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: setting("vcs.revision", "a6de9c7f00112233", "vcs.modified", "false")}, "devel+a6de9c7f0011"},
		{"built from a changed checkout", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: setting("vcs.revision", "a6de9c7f00112233", "vcs.modified", "true")}, "devel+a6de9c7f0011-dirty"},
		{"no vcs stamp", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "devel"},
		{"no build info", nil, "devel"},
	} {
		if got := versionFrom(tc.info); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
