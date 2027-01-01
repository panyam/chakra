package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// stopsAt feeds text to the check four characters at a time and returns how
// much of it had come when the check stopped it, or -1.
func stopsAt(t *testing.T, cfg LoopConfig, text string) (int, string) {
	t.Helper()
	check := NewLoopCheck(cfg)
	for i := 4; i <= len(text); i += 4 {
		v, err := check(context.Background(), PartialReply{Step: 1, Text: text[:i]})
		if err != nil || v.Stop != "" {
			t.Fatalf("%+v %v", v, err)
		}
		if v.Retry != "" {
			return i, v.Retry
		}
	}
	return -1, ""
}

// The first is a reply that Qwen2.5-Coder 14B wrote until its token limit
// (#276).
func TestLoopCheckStopsALoop(t *testing.T) {
	const datalog = ` + http.pattern(?cs) + loc.home(?cs, "ollama", ?u, ?s1) + not(http.request(?t1) + loc.home(?t1, "langchaingo", ?u1, ?s2))`
	for name, c := range map[string]struct {
		text   string
		within int
		phrase string
	}{
		"datalog":     {"try http.route(?cs)" + strings.Repeat(datalog, 10), 850, "langchaingo"},
		"one word":    {"The type is " + strings.Repeat("interface", 200), 450, "interface"},
		"lines":       {"Plan:\n" + strings.Repeat("- Read the file again.\n", 60), 450, "Read the file"},
		"blank space": {`{"a": 1,` + strings.Repeat("\n", 3000), 1650, `\n`},
		"accents":     {strings.Repeat("déjà vu, ", 200), 450, "vu"},
	} {
		at, note := stopsAt(t, LoopConfig{}, c.text)
		if at < 0 || at > c.within || !strings.Contains(note, c.phrase) {
			t.Errorf("%s: stopped at %d of %d with %q", name, at, len(c.text), note)
		}
	}
}

func TestLoopCheckPassesWhatOnlyLooksAlike(t *testing.T) {
	var rows, list strings.Builder
	for i := range 80 {
		fmt.Fprintf(&rows, "| user%d@example.com | active | 2026-01-%02d |\n", i, i%28+1)
		fmt.Fprintf(&list, "%d. Run the tests again and check the output.\n", i+1)
	}
	for name, text := range map[string]string{
		"table":           "| a | b | c |\n|---|---|---|\n" + rows.String(),
		"table rule":      "|" + strings.Repeat("-----|", 40) + "\n| x |",
		"numbered list":   list.String(),
		"heading rule":    "Title\n" + strings.Repeat("=", 120) + "\ntext",
		"closing braces":  strings.Repeat("\t}\n", 12),
		"zeros":           "[" + strings.Repeat("0, ", 100) + "0]",
		"a few same rows": "INSERT INTO t VALUES\n" + strings.Repeat("  ('test', 'test@example.com', true),\n", 5) + ";",
		"ended elsewhere": strings.Repeat("ha", 150) + " anyway, the fix is in.",
	} {
		if at, note := stopsAt(t, LoopConfig{}, text); at >= 0 {
			t.Errorf("%s: stopped at %d with %q", name, at, note)
		}
	}
}

func TestLoopConfigLimits(t *testing.T) {
	text := strings.Repeat("abcdefgh", 5)
	for _, c := range []struct {
		cfg  LoopConfig
		want bool
	}{
		{LoopConfig{}, false},
		{LoopConfig{Repeats: 5, MinChars: 1}, true},
		{LoopConfig{Repeats: 6, MinChars: 1}, false},
		{LoopConfig{Repeats: 5, MinChars: 60}, false},
		{LoopConfig{Repeats: 5, MinChars: 1, MaxPhrase: 7}, false},
		{LoopConfig{Repeats: 1, MinChars: 1}, true}, // raised to 2
	} {
		if at, _ := stopsAt(t, c.cfg, text); (at >= 0) != c.want {
			t.Errorf("%+v: stopped at %d", c.cfg, at)
		}
	}
	if at, _ := stopsAt(t, LoopConfig{Repeats: 1, MinChars: 1}, "abcdefgh"); at >= 0 {
		t.Errorf("one copy of a phrase counted as a loop, at %d", at)
	}
}

// The note goes back to the model, so a long phrase is cut.
func TestLoopNoteIsShort(t *testing.T) {
	phrase := strings.Repeat("a long phrase ", 20) + "end. "
	if at, note := stopsAt(t, LoopConfig{}, strings.Repeat(phrase, 8)); at < 0 || len(note) > 320 {
		t.Errorf("stopped at %d with a %d-character note: %s", at, len(note), note)
	}
}

func TestALoopingModelGetsAnotherTry(t *testing.T) {
	loop := StubTurn{}
	for range 1000 {
		loop.Deltas = append(loop.Deltas, Delta{Kind: DeltaText, Text: "and on "})
	}
	res, events, err := runTurnEnd(t, RunnerConfig{Provider: NewStubProvider(loop, streamed("fine")), ReplyChecks: []ReplyCheck{NewLoopCheck(LoopConfig{})}})
	if err != nil || res.Text != "fine" || len(kindsOf(events, EventTextDelta)) > 70 {
		t.Errorf("%+v %v after %d pieces", res, err, len(kindsOf(events, EventTextDelta)))
	}
}

func BenchmarkLoopCheck(b *testing.B) {
	var sb strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&sb, "line %d of a long reply that never repeats\n", i)
	}
	check := NewLoopCheck(LoopConfig{})
	for b.Loop() {
		if v, _ := check(context.Background(), PartialReply{Text: sb.String()}); v.Retry != "" {
			b.Fatal(v)
		}
	}
}
