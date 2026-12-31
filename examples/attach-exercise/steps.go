package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server/hostclient"
)

// setup is what a run varies.
type setup struct {
	newA newClient
	// noApproval, noWait and noChange break the demo, for the tests.
	noApproval, noWait, noChange bool
}

type result struct {
	step string
	err  error
	// skipped says an earlier step failed, so this one didn't run.
	skipped bool
}

// run plays the seven steps in order. A step that fails stops the rest, since
// each one starts from where the last one ended.
func run(ctx context.Context, s setup) []result {
	d := newDemo(s.noApproval, s.noWait)
	defer d.close()
	var session string
	var a participant
	var b *goClient
	defer func() {
		if a != nil {
			a.Kill()
		}
		if b != nil {
			b.Kill()
		}
	}()

	steps := []struct {
		name string
		do   func() error
	}{
		{"1 a server starts with one session", func() error {
			created, err := hostclient.New(d.url, hostclient.Options{}).CreateSession(ctx, hostclient.CreateOptions{})
			if err != nil {
				return err
			}
			session = created.ID()
			// B only watches until step 3. Its events show what A did.
			b, err = attach(ctx, d.url, session, labelB)
			return err
		}},
		{"2 client A attaches and submits the task", func() error {
			var err error
			if a, err = s.newA(ctx, d.url, session); err != nil {
				return err
			}
			if err := a.Submit(task); err != nil {
				return err
			}
			in, err := b.waitFor(ctx, host.HostUserInput)
			switch {
			case err != nil && a.Exited() != nil:
				return a.Exited()
			case err == nil && in.Message != task:
				return fmt.Errorf("the session got %q", in.Message)
			}
			return err
		}},
		{"3 both clients see the approval prompt", func() error {
			if err := b.ShowsAsk(ctx, true); err != nil {
				return fmt.Errorf("client B: %w", err)
			}
			if err := a.ShowsAsk(ctx, true); err != nil {
				return fmt.Errorf("client A: %w", err)
			}
			return nil
		}},
		{"4 B approves, A's prompt goes away, the command runs", func() error {
			if err := b.Approve(ctx); err != nil {
				return err
			}
			if err := a.ShowsAsk(ctx, false); err != nil {
				return fmt.Errorf("client A: %w", err)
			}
			select {
			case <-d.started:
				return nil
			case <-time.After(5 * time.Second):
				return errors.New("the command didn't start")
			}
		}},
		{"5 A is killed mid-turn, and the turn finishes", func() error {
			// Without a wait the turn is over within milliseconds.
			if s.noWait {
				_, _ = b.waitFor(ctx, host.HostTurnDone)
			}
			a.Kill()
			a = nil
			if b.count(host.HostTurnDone) > 0 {
				return errors.New("the turn was over before the kill, so this shows nothing")
			}
			d.finish()
			_, err := b.waitFor(ctx, host.HostTurnDone)
			return err
		}},
		{"6 A comes back and shows the whole turn once", func() error {
			var err error
			if a, err = s.newA(ctx, d.url, session); err != nil {
				return err
			}
			return a.ShowsTurnOnce(ctx)
		}},
		{"7 B changes the approval mode, and A and a new client show it", func() error {
			mode := "allow"
			if s.noChange {
				mode = "ask"
			}
			if err := b.SetApprovals(ctx, mode); err != nil {
				return err
			}
			if err := a.ShowsChange(ctx, "allow"); err != nil {
				return fmt.Errorf("client A: %w", err)
			}
			st, err := hostclient.New(d.url, hostclient.Options{}).Session(session).Status(ctx)
			if err == nil && st.GetApprovalMode() != "allow" {
				err = fmt.Errorf("a new client reads approval mode %q", st.GetApprovalMode())
			}
			return err
		}},
	}
	var out []result
	failed := false
	for _, st := range steps {
		if failed {
			out = append(out, result{step: st.name, skipped: true})
			continue
		}
		err := st.do()
		failed = err != nil
		out = append(out, result{step: st.name, err: err})
	}
	return out
}

// report prints a line per step and returns how many didn't pass.
func report(w io.Writer, clients string, results []result) int {
	fmt.Fprintf(w, "attach-exercise, client A = %s\n", clients)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	bad := 0
	for _, r := range results {
		switch {
		case r.skipped:
			bad++
			fmt.Fprintf(tw, "NOT RUN\t%s\t\n", r.step)
		case r.err != nil:
			bad++
			fmt.Fprintf(tw, "FAIL\t%s\t%v\n", r.step, r.err)
		default:
			fmt.Fprintf(tw, "PASS\t%s\t\n", r.step)
		}
	}
	tw.Flush()
	fmt.Fprintf(w, "%d of %d steps pass\n", len(results)-bad, len(results))
	return bad
}
