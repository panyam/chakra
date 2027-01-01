package git

import (
	"context"
	"errors"
	"testing"
)

func started(t *testing.T, cfg Config) *Extension {
	t.Helper()
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.TurnStart(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestChangedThisTurn(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		do   func(t *testing.T, dir string)
		want bool
	}{
		{"nothing", func(*testing.T, string) {}, false},
		{"an edit", func(t *testing.T, dir string) { write(t, dir, "a.txt", "one\n") }, true},
		{"a new file", func(t *testing.T, dir string) { write(t, dir, "new.txt", "x") }, true},
		{"an edit the turn committed", func(t *testing.T, dir string) {
			write(t, dir, "a.txt", "one\n")
			sh(t, dir, "commit", "-qam", "edit")
		}, true},
		{"an edit taken back", func(t *testing.T, dir string) {
			write(t, dir, "a.txt", "one\n")
			write(t, dir, "a.txt", "one\ntwo\n")
		}, false},
		{"an ignored file", func(t *testing.T, dir string) { write(t, dir, "out.log", "x") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := repo(t)
			write(t, dir, ".gitignore", "*.log\n")
			write(t, dir, "dirty.txt", "the user's own unfinished work")
			e := started(t, Config{Roots: []string{dir}})
			tc.do(t, dir)
			for range 2 {
				if got, err := e.ChangedThisTurn(ctx); err != nil || got != tc.want {
					t.Fatalf("ChangedThisTurn = %v, %v, want %v", got, err, tc.want)
				}
			}
			e.TurnEnd(ctx, nil, nil)
			if got := !e.LastTurn().Empty(); got != tc.want {
				t.Errorf("asking mid-turn changed the turn's diff: %+v", e.LastTurn())
			}
		})
	}
}

func TestChangedThisTurnSaysWhenItCantTell(t *testing.T) {
	ctx := context.Background()
	dir, notes := repo(t), t.TempDir()
	e := started(t, Config{Roots: []string{dir, notes}})
	if _, err := e.ChangedThisTurn(ctx); !errors.Is(err, ErrNoRepository) {
		t.Errorf("a root outside git: err = %v", err)
	}
	write(t, dir, "a.txt", "one\n")
	if got, err := e.ChangedThisTurn(ctx); err != nil || !got {
		t.Errorf("a change it can see: %v, %v", got, err)
	}
	fresh, err := New(Config{Roots: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.ChangedThisTurn(ctx); err == nil {
		t.Error("no turn has started, and it answered")
	}
}

func TestChangedThisTurnSeesARepositoryMadeMidTurn(t *testing.T) {
	dir := t.TempDir()
	e := started(t, Config{Roots: []string{dir}, AllowNone: true})
	sh(t, dir, "init", "-q")
	write(t, dir, "main.go", "package main\n")
	if got, err := e.ChangedThisTurn(context.Background()); err != nil || !got {
		t.Errorf("ChangedThisTurn = %v, %v", got, err)
	}
}
