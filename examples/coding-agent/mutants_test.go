package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMutate(t *testing.T) {
	src := `package p

func f(xs []int, ok bool) (int, error) {
	n := 0
	for _, x := range xs {
		if x > 3 && ok {
			n++
			continue
		}
		log(x)
	}
	if err := g(); err != nil {
		return 0, err
	}
	if ok {
		n = n + 1
	}
	return n, nil
}
`
	every := map[int]bool{}
	for i := range 20 {
		every[i] = true
	}
	ms, err := mutate("p.go", []byte(src), every)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		got = append(got, strings.TrimPrefix(m.String(), "p.go:"))
	}
	want := []string{
		"4 0 becomes 1",
		"6 && becomes || in x > 3 && ok", "6 > becomes >= in x > 3", "6 3 becomes 4",
		"7 deletes n++", "8 deletes continue", "10 deletes log(x)",
		"13 0 becomes 1",
		"15 negates ok", "16 deletes n = n + 1", "16 + becomes - in n + 1", "16 1 becomes 2",
	}
	if !slices.Equal(got, want) {
		t.Errorf("mutants:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	some, err := mutate("p.go", []byte(src), map[int]bool{8: true})
	if err != nil || len(some) != 1 || some[0].Line != 8 {
		t.Errorf("only line 8 was added: %v, %v", some, err)
	}
	if got := spread(ms, 3); len(got) != 3 || got[0].Line != 4 || got[1].Line != 7 || got[2].Line != 15 {
		t.Errorf("spread over the file: %v", got)
	}
}

// The stub repo's fix is Max. A spec that tries one list misses the mutants
// that only an empty list or a tie shows, and a fuller one catches more.
func TestMutantsMeasureASpec(t *testing.T) {
	tf, err := stubTasks(t.TempDir(), "http://unused")
	if err != nil {
		t.Fatal(err)
	}
	task := tf.Tasks[0]
	added, err := addedLines(tf.Repo, task)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 1 || !added["stats/max.go"][5] {
		t.Fatalf("addedLines = %v, want stats/max.go and no test file", added)
	}
	score := func(calls ...string) (caught, built int) {
		spec := &Spec{Cases: []Case{{ID: "max", Do: func(l *Lab) error { return stubMaxIs(l, calls...) }}}}
		results, err := runMutants(context.Background(), tf.Repo, task, spec, -1, filepath.Join(t.TempDir(), "m"))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range results {
			if r.Built {
				built++
				if r.Caught != "" {
					caught++
				}
			}
		}
		return caught, built
	}
	weak, n := score("{4, 9, 2} 9")
	strong, m := score("{4, 9, 2} 9", "{} 0", "{-3, -1, -2} -1")
	if n == 0 || n != m || weak == 0 || weak >= strong {
		t.Errorf("one list catches %d/%d, three catch %d/%d", weak, n, strong, m)
	}
}
