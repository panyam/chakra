package main

import (
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"quote", "2500"}, "USD 0.85\n"},
		{[]string{"rate", "us-ca", "books"}, "CA books 0%\n"},
		{[]string{"rate", "DE"}, "DE VAT 19% incl.\n"},
		{[]string{"reprice", "33.33", "15"}, "USD 28.34\n"},
		{[]string{"age", "2026-01-10", "2026-03-01"}, "50 days\n"},
		{[]string{"v1due", "2026-03-22", "14"}, "2026-04-05\n"},
	}
	for _, c := range cases {
		var b strings.Builder
		if err := run(c.args, &b); err != nil {
			t.Errorf("%v: %v", c.args, err)
			continue
		}
		if b.String() != c.want {
			t.Errorf("%v = %q, want %q", c.args, b.String(), c.want)
		}
	}
}

func TestRunRejects(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}, {"quote"}, {"quote", "-5"}, {"rate", "FR"}} {
		if err := run(args, &strings.Builder{}); err == nil {
			t.Errorf("%v should fail", args)
		}
	}
}
