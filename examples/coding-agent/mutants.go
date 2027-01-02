package main

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A spec that passes a broken fix is a weak spec. To measure one, make a
// small change to a line the PR added, and see whether some case or fuzzer
// fails. A change that nothing catches points to a missing case, or to code
// the issue didn't ask for.

// mutant is one small change to one line the PR added.
type mutant struct {
	File       string // the path in the tree
	Line       int
	start, end int    // the bytes it replaces
	With       string // what it puts there
	What       string
}

func (m mutant) String() string { return fmt.Sprintf("%s:%d %s", m.File, m.Line, m.What) }

var hunk = regexp.MustCompile(`^@@ -\S+ \+(\d+)(?:,(\d+))? @@`)

// addedLines are the lines that the fix added or changed in each Go file,
// leaving out tests and generated code.
func addedLines(repo string, t Task) (map[string]map[int]bool, error) {
	out, err := run(repo, "git", "diff", "--unified=0", "--no-color", "--no-ext-diff", "--src-prefix=a/", "--dst-prefix=b/", t.Base, t.Fix, "--", "*.go")
	if err != nil {
		return nil, err
	}
	added := map[string]map[int]bool{}
	file := ""
	for line := range strings.Lines(out) {
		if f, ok := strings.CutPrefix(line, "+++ b/"); ok {
			file = strings.TrimSpace(f)
			if strings.HasSuffix(file, "_test.go") || strings.HasSuffix(file, ".pb.go") || strings.HasSuffix(file, ".connect.go") {
				file = ""
			}
			continue
		}
		if strings.HasPrefix(line, "+++ ") {
			file = ""
		}
		m := hunk.FindStringSubmatch(line)
		if m == nil || file == "" {
			continue
		}
		first, _ := strconv.Atoi(m[1])
		n := 1
		if m[2] != "" {
			n, _ = strconv.Atoi(m[2])
		}
		if added[file] == nil {
			added[file] = map[int]bool{}
		}
		for i := range n {
			added[file][first+i] = true
		}
	}
	return added, nil
}

// flips are the operators a mutant swaps.
var flips = map[token.Token]token.Token{
	token.EQL: token.NEQ, token.NEQ: token.EQL,
	token.LSS: token.LEQ, token.LEQ: token.LSS,
	token.GTR: token.GEQ, token.GEQ: token.GTR,
	token.LAND: token.LOR, token.LOR: token.LAND,
	token.ADD: token.SUB, token.SUB: token.ADD,
}

// mutate lists the mutants of src on the given lines. It swaps an operator,
// negates a condition, flips a true or false, adds one to a number, and
// deletes a call, an assignment, a defer, a break or a continue. It leaves an
// err != nil check alone, since flipping one breaks every run and says
// little about the spec.
func mutate(file string, src []byte, lines map[int]bool) ([]mutant, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(f.Imports, func(i *ast.ImportSpec) bool { return i.Path.Value == `"testing"` }) {
		return nil, nil // a helper for tests, which no program runs
	}
	var out []mutant
	add := func(from, to token.Pos, with, what string) {
		p := fset.Position(from)
		if lines[p.Line] {
			out = append(out, mutant{File: file, Line: p.Line, start: p.Offset, end: fset.Position(to).Offset, With: with, What: what})
		}
	}
	text := func(n ast.Node) string {
		s := strings.Join(strings.Fields(string(src[fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset])), " ")
		if r := []rune(s); len(r) > 60 {
			s = string(r[:60]) + "…"
		}
		return s
	}
	remove := func(n ast.Node) { add(n.Pos(), n.End(), "", "deletes "+text(n)) }
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			if isErrCheck(n) {
				return false
			}
			if to, ok := flips[n.Op]; ok {
				add(n.OpPos, n.OpPos+token.Pos(len(n.Op.String())), to.String(), fmt.Sprintf("%s becomes %s in %s", n.Op, to, text(n)))
			}
		case *ast.IfStmt:
			// A condition that is a comparison gets its operator swapped.
			if _, ok := n.Cond.(*ast.BinaryExpr); !ok {
				add(n.Cond.Pos(), n.Cond.End(), "!("+string(src[fset.Position(n.Cond.Pos()).Offset:fset.Position(n.Cond.End()).Offset])+")", "negates "+text(n.Cond))
			}
		case *ast.Ident:
			if to, ok := map[string]string{"true": "false", "false": "true"}[n.Name]; ok {
				add(n.Pos(), n.End(), to, n.Name+" becomes "+to)
			}
		case *ast.BasicLit:
			if v, err := strconv.Atoi(n.Value); n.Kind == token.INT && err == nil {
				add(n.Pos(), n.End(), strconv.Itoa(v+1), fmt.Sprintf("%d becomes %d", v, v+1))
			}
		case *ast.ExprStmt, *ast.DeferStmt, *ast.IncDecStmt, *ast.BranchStmt:
			remove(n)
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE {
				remove(n)
			}
		}
		return true
	})
	return out, nil
}

func isErrCheck(b *ast.BinaryExpr) bool {
	x, okX := b.X.(*ast.Ident)
	y, okY := b.Y.(*ast.Ident)
	return okX && okY && strings.HasSuffix(strings.ToLower(x.Name), "err") && y.Name == "nil"
}

// spread keeps n of ms, evenly spaced, so every file the PR touched gets a
// share. n <= 0 keeps them all.
func spread(ms []mutant, n int) []mutant {
	if n <= 0 || len(ms) <= n {
		return ms
	}
	out := make([]mutant, n)
	for i := range n {
		out[i] = ms[i*len(ms)/n]
	}
	return out
}

// mutantResult is what became of one mutant.
type mutantResult struct {
	mutant
	Built  bool   // false when the change doesn't compile, so it doesn't count
	Caught string // the case or fuzzer that failed, or "" for none
}

const (
	mutantWorkers = 4
	mutantSeeds   = 4
	// mutantTimeout stops a mutant that loops forever, which counts as
	// caught.
	mutantTimeout = 3 * time.Minute
)

// runMutants tries up to n mutants of t's fix against spec. Each worker has
// its own copy of the fix's tree under dir, and changes one line of it at a
// time.
func runMutants(ctx context.Context, tf *TaskFile, t Task, spec *Spec, n int, dir string) ([]mutantResult, error) {
	added, err := addedLines(tf.path(tf.Repo), t)
	if err != nil {
		return nil, err
	}
	if len(added) == 0 {
		return nil, fmt.Errorf("-mutants changes Go code, and the fix for %s added no Go line", t.label())
	}
	// Each copy of the tree and its binaries is hundreds of megabytes.
	defer os.RemoveAll(dir)
	var workers []string
	for i := range mutantWorkers {
		src := filepath.Join(dir, fmt.Sprint(i), "tree")
		if _, err := prepareTree(ctx, tf, t.Fix, "", src, "mutant"); err != nil {
			return nil, err
		}
		workers = append(workers, src)
	}
	var ms []mutant
	for _, file := range slices.Sorted(maps.Keys(added)) {
		src, err := os.ReadFile(filepath.Join(workers[0], file))
		if err != nil {
			return nil, err
		}
		some, err := mutate(file, src, added[file])
		if err != nil {
			return nil, err
		}
		ms = append(ms, some...)
	}
	ms = spread(ms, n)
	results := make([]mutantResult, len(ms))
	work := make(chan int)
	errs := make([]error, mutantWorkers)
	var wg sync.WaitGroup
	for w, tree := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				if errs[w] == nil {
					results[i], errs[w] = tryMutant(ctx, tree, ms[i], spec)
				}
			}
		}()
	}
	for i := range ms {
		work <- i
	}
	close(work)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

// tryMutant applies m to the tree at src, runs the spec, and puts the file
// back.
func tryMutant(ctx context.Context, src string, m mutant, spec *Spec) (mutantResult, error) {
	res := mutantResult{mutant: m}
	path := filepath.Join(src, m.File)
	orig, err := os.ReadFile(path)
	if err != nil {
		return res, err
	}
	if err := os.WriteFile(path, slices.Concat(orig[:m.start], []byte(m.With), orig[m.end:]), 0o644); err != nil {
		return res, err
	}
	defer os.WriteFile(path, orig, 0o644)
	if _, err := run(filepath.Dir(path), "go", "build", "-o", os.DevNull, "."); err != nil {
		return res, nil
	}
	res.Built = true
	// The binaries are this mutant's own, so they go when it's done.
	scratch := filepath.Join(filepath.Dir(src), "mutant")
	defer os.RemoveAll(scratch)
	t, err := newTree(src, filepath.Join(scratch, "bin"), "mutant")
	if err != nil {
		return res, err
	}
	ctx, cancel := context.WithTimeout(ctx, mutantTimeout)
	defer cancel()
	res.Caught = firstFailure(ctx, t, spec, filepath.Join(scratch, "runs"))
	return res, nil
}

// firstFailure runs spec's cases on t, then its fuzzers, and returns the
// name of one that fails. It stops the rest as soon as it has one.
func firstFailure(ctx context.Context, t *tree, spec *Spec, runs string) string {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	caught := ""
	fail := func(name string) {
		mu.Lock()
		defer mu.Unlock()
		if caught == "" {
			caught = name
			cancel()
		}
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, mutantWorkers)
	each := func(name string, f func(dir string) string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() == nil && f(filepath.Join(runs, name)) != "" {
				fail(name)
			}
		}()
	}
	for _, c := range spec.Cases {
		each(c.ID, func(dir string) string { return runCase(ctx, t, c, dir) })
	}
	wg.Wait()
	for _, f := range spec.Fuzz {
		for seed := range mutantSeeds {
			each(fmt.Sprintf("fuzz %s seed %d", f.ID, seed), func(dir string) string {
				_, why := runSeed(ctx, t, f, seed, dir)
				return why
			})
		}
	}
	wg.Wait()
	return caught
}

// reportMutants writes how many of the fix's mutants the spec catches, and
// each one it doesn't. dir/mutants.txt says what caught each.
func reportMutants(ctx context.Context, tf *TaskFile, t Task, spec *Spec, n int, dir string, w io.Writer) error {
	results, err := runMutants(ctx, tf, t, spec, n, filepath.Join(dir, "trees"))
	if err != nil {
		return err
	}
	built, caught := 0, 0
	var missed []string
	var all strings.Builder
	for _, r := range results {
		by := r.Caught
		switch {
		case !r.Built:
			fmt.Fprintf(&all, "%s: doesn't build\n", r.mutant)
			continue
		case by != "":
			caught++
		default:
			by = "nothing"
			missed = append(missed, fmt.Sprintf("  nothing catches %s", r.mutant))
		}
		built++
		fmt.Fprintf(&all, "%s: caught by %s\n", r.mutant, by)
	}
	if err := os.WriteFile(filepath.Join(dir, "mutants.txt"), []byte(all.String()), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(w, "  mutants of the fix: %d/%d caught\n", caught, built)
	for _, m := range missed {
		fmt.Fprintln(w, m)
	}
	return nil
}
