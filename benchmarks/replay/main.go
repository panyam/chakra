// Command replay sends one saved model call again, many times, with one thing
// changed (#769). A transcript shows that a model got a call wrong. This shows
// whether another description, key name or tool set would have helped, for
// the price of single calls instead of whole runs. See README.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/panyam/chakra/surfaces"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "replay:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, argv []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	requests := fs.String("requests", "", "the directory agentchat exec --save-requests wrote")
	repo := fs.String("repo", "", "the git repo the run worked in")
	base := fs.String("base", "", "the commit the run started from")
	root := fs.String("root", "", "where the run's workspace was (default: repo, beside -requests)")
	pick := fs.String("moments", "", "comma-separated request numbers to replay; empty lists the ones there are, and sends nothing")
	variantsPath := fs.String("variants", "", "a JSON file with the variants to compare with the unchanged request")
	profile := fs.String("profile", "", "the agentchat config with -live's connection")
	live := fs.String("live", "", "the connection to send to; empty prints what would be sent, and sends nothing")
	times := fs.Int("times", 10, "how often to send each variant of each moment")
	par := fs.Int("par", 4, "how many calls run at once")
	out := fs.String("out", "", "also write every answer to this file, as JSON lines")
	again := fs.String("report", "", "comma-separated -out files: print one report over all of them, and send nothing")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if *again != "" {
		return reportFiles(stdout, strings.Split(*again, ","))
	}
	if *requests == "" || *repo == "" || *base == "" {
		return errors.New("-requests, -repo and -base are required")
	}
	if *times < 1 || *par < 1 {
		return errors.New("-times and -par must be at least 1")
	}
	if *root == "" {
		*root = filepath.Join(*requests, "..", "repo")
	}
	oldRoot, err := filepath.Abs(*root)
	if err != nil {
		return err
	}
	repoDir, err := filepath.Abs(*repo)
	if err != nil {
		return err
	}
	reqs, err := surfaces.LoadSavedRequests(*requests)
	if err != nil {
		return err
	}
	all := moments(reqs)
	tmp, err := os.MkdirTemp("", "replay-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	scratchOf := func(m moment) (*scratch, error) {
		return newScratch(ctx, repoDir, *base, oldRoot, filepath.Join(tmp, strconv.Itoa(m.N)), m)
	}

	if *pick == "" {
		for _, m := range all {
			state := "ok"
			if _, err := scratchOf(m); err != nil {
				state = "can't be graded: " + err.Error()
			}
			fmt.Fprintf(stdout, "%4d  ~%dk tokens  %s\n", m.N, m.tokens()/1000, state)
			for _, w := range m.Answer {
				fmt.Fprintf(stdout, "      %s: %s\n", w.Call.Name, clip(strings.ReplaceAll(w.Result, oldRoot+"/", "")))
			}
		}
		return nil
	}

	variants, err := readVariants([]byte("[]"))
	if *variantsPath != "" {
		b, rerr := os.ReadFile(*variantsPath)
		if rerr != nil {
			return rerr
		}
		variants, err = readVariants(b)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", *variantsPath, err)
	}
	var jobs []job
	tokens := 0
	for _, s := range strings.Split(*pick, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return fmt.Errorf("-moments: %q is not a number", s)
		}
		i := slices.IndexFunc(all, func(m moment) bool { return m.N == n })
		if i < 0 {
			return fmt.Errorf("-moments: request %d didn't change a file", n)
		}
		sc, err := scratchOf(all[i])
		if err != nil {
			return fmt.Errorf("moment %d can't be graded: %w", n, err)
		}
		t := &tree{scratch: sc}
		for _, v := range variants {
			req, err := v.apply(all[i].Request)
			if err != nil {
				return fmt.Errorf("variant %q on moment %d: %w", v.Name, n, err)
			}
			jobs = append(jobs, job{moment: all[i], variant: v, req: req, tree: t})
			tokens += all[i].tokens()
		}
	}
	fmt.Fprintf(stdout, "%d calls, about %dk input tokens in all\n", len(jobs)**times, tokens**times/1000)
	if *live == "" {
		return nil
	}
	model, err := surfaces.LiveModel(*profile, *live)
	if err != nil {
		return err
	}
	var enc *json.Encoder
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			return err
		}
		defer f.Close()
		enc = json.NewEncoder(f)
	}
	var answers []answer
	var writeErr error
	replay(ctx, model.Provider, jobs, *times, *par, func(a answer) {
		answers = append(answers, a)
		if enc != nil && writeErr == nil {
			writeErr = enc.Encode(a)
		}
	})
	report(stdout, variants, answers)
	return errors.Join(writeErr, ctx.Err())
}

// reportFiles prints one report over the answers in every file, so moments
// from several runs count together.
func reportFiles(w io.Writer, paths []string) error {
	var answers []answer
	variants := []variant{{Name: unchanged}}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		dec := json.NewDecoder(f)
		for dec.More() {
			var a answer
			if err := dec.Decode(&a); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			answers = append(answers, a)
			if !slices.ContainsFunc(variants, func(v variant) bool { return v.Name == a.Variant }) {
				variants = append(variants, variant{Name: a.Variant})
			}
		}
	}
	slices.SortFunc(variants[1:], func(a, b variant) int { return strings.Compare(a.Name, b.Name) })
	report(w, variants, answers)
	return nil
}

// tokens is a rough size, at four bytes a token.
func (m moment) tokens() int {
	b, err := json.Marshal(m.Request)
	if err != nil {
		return 0
	}
	return len(b) / 4
}
