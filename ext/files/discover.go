package files

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/panyam/mcpkit/core"
)

// DefaultExclude is skipped by list_files and search_files unless a Config
// overrides it.
//
// An agent almost never wants the contents of these directories, and they are
// large enough to swamp a result set. The list is deliberately NOT sourced from
// .gitignore. That file says what should not be committed, and that is a
// different question from what is worth reading. A .env is ignored and is
// sometimes exactly what is needed; a vendored dependency is committed and is
// usually noise. Neither set contains the other, so borrowing one for the
// other quietly does the wrong thing in both directions.
var DefaultExclude = []string{
	".git", "node_modules", "vendor", "dist", "build", "target",
	".venv", "__pycache__", ".next", ".cache",
}

// Default result limits. They bound how much work a call does and how much
// comes back. They are not a context-window mechanism. agent.OffloadingSource
// already stores oversized results out of band. Duplicating that here would
// give two truncation mechanisms that disagree about the same output.
const (
	// defaultListLimit caps paths returned by one list_files call.
	defaultListLimit = 500

	// defaultSearchLimit caps matches returned by one search_files call.
	defaultSearchLimit = 100

	// maxSearchFileSize skips files larger than this when searching. A
	// minified bundle or a checked-in dump matches noisily and reading it is
	// most of the cost of a search.
	maxSearchFileSize = 2 << 20 // 2 MiB

	// binarySniffLen is how much of a file is examined for a NUL byte before
	// treating it as binary.
	binarySniffLen = 8192

	// maxMatchLineLen truncates a single reported line, so one minified row
	// cannot consume the whole result budget.
	maxMatchLineLen = 300
)

// walkOpts is the shared traversal configuration for both discovery tools.
type walkOpts struct {
	root    *workspaceRoot
	dir     string
	exclude []string
	limit   int
}

// walkTarget is one root and the subtree within it to traverse. A call with no
// dir produces one target per root, so a listing spans the whole workspace
// rather than whichever root happened to be first.
type walkTarget struct {
	root *workspaceRoot
	dir  string
}

// excluded reports whether a directory name is skipped.
//
// Matching is on the base name rather than the full path, so an entry in the
// default list such as `node_modules` matches anywhere, not only at the root. A
// caller wanting a path-anchored rule can pass a pattern and it is matched with
// path.Match against both forms.
func excluded(patterns []string, name, rel string) bool {
	for _, p := range patterns {
		if p == name {
			return true
		}
		if ok, err := path.Match(p, name); err == nil && ok {
			return true
		}
		if ok, err := path.Match(p, rel); err == nil && ok {
			return true
		}
	}
	return false
}

// walkResult is what a traversal produced, including what it left out.
//
// The counts exist so the caller can say so. A truncated list that does not
// admit it reads as a complete answer. That is the same class of failure as an
// edit silently applying to a stale file.
type walkResult struct {
	paths      []string
	skippedDir []string
	truncated  bool
	total      int
}

// walk traverses one root, honouring excludes and the limit.
//
// It walks fs.WalkDir over the Root's fs.FS rather than filepath.WalkDir over
// a joined path, and that choice confines it. The walk cannot leave the root.
// It reports a symlinked directory as a plain entry and does not descend into
// it, so neither an escape nor a cycle is reachable. The listing keeps a
// symlink as a name, since knowing it exists is useful. Only reading through
// it is refused.
func (s *Source) walk(o walkOpts) (walkResult, error) {
	var res walkResult
	seenDir := map[string]bool{}

	err := fs.WalkDir(o.root.h.FS(), o.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// One unreadable directory should not abort a listing of
			// everything else. It is recorded as skipped rather than dropped.
			if d != nil && d.IsDir() {
				if !seenDir[p] {
					seenDir[p] = true
					res.skippedDir = append(res.skippedDir, p)
				}
				return fs.SkipDir
			}
			return nil
		}
		if p == o.dir {
			return nil
		}
		if d.IsDir() {
			if excluded(o.exclude, d.Name(), p) {
				if !seenDir[p] {
					seenDir[p] = true
					res.skippedDir = append(res.skippedDir, p)
				}
				return fs.SkipDir
			}
			return nil
		}
		res.total++
		if len(res.paths) >= o.limit {
			res.truncated = true
			return nil
		}
		res.paths = append(res.paths, p)
		return nil
	})
	if err != nil {
		return walkResult{}, err
	}
	return res, nil
}

// isBinary reports whether content looks binary, by the presence of a NUL byte
// in its leading bytes. grep uses the same heuristic, and it is only a
// heuristic. A UTF-16 text file trips it, and a binary with no early NUL does
// not.
func isBinary(b []byte) bool {
	if len(b) > binarySniffLen {
		b = b[:binarySniffLen]
	}
	return bytes.IndexByte(b, 0) >= 0
}

// compilePattern turns the query into a matcher.
//
// A pattern that does not compile is returned as an error naming it, never as
// zero matches. A caller acts on "no matches" and "your pattern was malformed"
// completely differently. A search that reported the second as the first would
// send the model looking for code that is there.
//
// Go's regexp is RE2, so there is no backtracking and a pathological pattern
// cannot hang the call.
func compilePattern(query string, literal bool) (*regexp.Regexp, error) {
	if query == "" {
		return nil, fmt.Errorf("search_files needs a non-empty query")
	}
	expr := query
	if literal {
		expr = regexp.QuoteMeta(query)
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid regex %q: %v; pass literal:true to search for it as plain text", query, err)
	}
	return re, nil
}

// match is one hit, rendered as path:line: text.
type match struct {
	path string
	line int
	text string
}

func (m match) String() string {
	t := strings.TrimRight(m.text, "\r\n")
	t = strings.TrimLeft(t, " \t")
	if len(t) > maxMatchLineLen {
		t = t[:maxMatchLineLen] + "…"
	}
	return fmt.Sprintf("%s:%d: %s", m.path, m.line, t)
}

// targetLabel names what a listing covered, for the "no files under X" and
// error messages. Several roots have no single name, so it says that. Picking
// one would read as though the others were not searched.
func targetLabel(targets []walkTarget) string {
	if len(targets) == 1 {
		return targets[0].root.abs(targets[0].dir)
	}
	return fmt.Sprintf("%d workspace roots", len(targets))
}

// walkTargets resolves the optional dir argument to the subtrees to traverse.
//
// Absent means every root. A workspace is the set of roots, and a listing that
// silently covered only the first would read as complete. A dir
// names one subtree of one root, resolved the same way every other path is.
func (s *Source) walkTargets(ctx context.Context, args map[string]any, action string) (targets []walkTarget, done func(), err error) {
	d, ok := dirArg(args)
	if !ok {
		roots := s.rootList()
		out := make([]walkTarget, 0, len(roots))
		for _, r := range roots {
			out = append(out, walkTarget{root: r, dir: "."})
		}
		return out, func() {}, nil
	}
	wr, rel, done, err := s.resolveRead(ctx, d, action)
	if err != nil {
		return nil, nil, err
	}
	return []walkTarget{{root: wr, dir: rel}}, done, nil
}

// dirArg reads the optional dir argument. ok is false when it asks for the
// whole workspace.
func dirArg(args map[string]any) (dir string, ok bool) {
	d, _ := args["dir"].(string)
	return d, d != "" && d != "." && d != "/"
}

// locate finds the target that a walked path came from.
func locate(targets []walkTarget, path string) (*workspaceRoot, string, bool) {
	for _, t := range targets {
		rel, err := filepath.Rel(t.root.path, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return t.root, rel, true
		}
	}
	return nil, "", false
}

// walkAll traverses every target and renders results as absolute paths.
//
// The limit is applied to the merged list rather than per root, so raising the
// number of roots does not quietly raise the cap. Each root is walked with the
// full limit, and the merge truncates. That over-collects by at most one limit
// per root, and the per-root walk never needs to know it has siblings.
func (s *Source) walkAll(targets []walkTarget, limit int) (walkResult, error) {
	var out walkResult
	for _, t := range targets {
		res, err := s.walk(walkOpts{root: t.root, dir: t.dir, exclude: s.exclude, limit: limit})
		if err != nil {
			return out, err
		}
		for _, p := range res.paths {
			out.paths = append(out.paths, t.root.abs(p))
		}
		for _, d := range res.skippedDir {
			out.skippedDir = append(out.skippedDir, t.root.abs(d))
		}
		out.total += res.total
		out.truncated = out.truncated || res.truncated
	}
	if len(out.paths) > limit {
		out.paths = out.paths[:limit]
		out.truncated = true
	}
	return out, nil
}

// limitArg reads an optional positive limit, falling back to a default. JSON
// numbers decode as float64, so an integer argument arrives as one.
func limitArg(args map[string]any, def int) int {
	switch v := args["limit"].(type) {
	case float64:
		if int(v) > 0 {
			return int(v)
		}
	case int:
		if v > 0 {
			return v
		}
	}
	return def
}

func (s *Source) list(ctx context.Context, args map[string]any) *core.ToolResult {
	targets, done, err := s.walkTargets(ctx, args, actionList)
	if err != nil {
		return toolError(err.Error())
	}
	defer done()
	dir := targetLabel(targets)
	limit := limitArg(args, defaultListLimit)

	res, err := s.walkAll(targets, limit)
	if err != nil {
		return toolError(escapeMessage(dir, err))
	}
	if len(res.paths) == 0 {
		return &core.ToolResult{
			Content:           []core.Content{{Type: "text", Text: fmt.Sprintf("no files under %s", dir)}},
			StructuredContent: map[string]any{"dir": dir, "paths": []string{}, "total": 0},
		}
	}

	var b strings.Builder
	b.WriteString(strings.Join(res.paths, "\n"))
	writeOmissions(&b, res, len(res.paths), res.total, "file")

	return &core.ToolResult{
		Content: []core.Content{{Type: "text", Text: b.String()}},
		StructuredContent: map[string]any{
			"dir": dir, "paths": res.paths, "total": res.total, "truncated": res.truncated,
		},
	}
}

func (s *Source) search(ctx context.Context, args map[string]any) *core.ToolResult {
	query, _ := args["query"].(string)
	literal, _ := args["literal"].(bool)
	re, err := compilePattern(query, literal)
	if err != nil {
		return toolError(err.Error())
	}
	targets, done, err := s.walkTargets(ctx, args, actionRead)
	if err != nil {
		return toolError(err.Error())
	}
	defer done()
	dir := targetLabel(targets)
	limit := limitArg(args, defaultSearchLimit)

	// Every file is a candidate, so the walk is unbounded and the limit is
	// applied to matches instead.
	walked, err := s.walkAll(targets, 1<<30)
	if err != nil {
		return toolError(escapeMessage(dir, err))
	}

	var matches []match
	var binary, unreadable, oversize int
	truncated := false
	total := 0

	for _, p := range walked.paths {
		wr, rel, found := locate(targets, p)
		if !found {
			unreadable++
			continue
		}
		info, err := fs.Stat(wr.h.FS(), rel)
		if err != nil {
			// A symlink pointing out of the root ends up here, on purpose.
			// It is still visible as a name and is never read through.
			unreadable++
			continue
		}
		if info.Size() > maxSearchFileSize {
			oversize++
			continue
		}
		content, err := fs.ReadFile(wr.h.FS(), rel)
		if err != nil {
			unreadable++
			continue
		}
		if isBinary(content) {
			binary++
			continue
		}
		hits := searchFile(re, p, content, 1<<30)
		total += len(hits)
		for _, h := range hits {
			if len(matches) >= limit {
				truncated = true
				continue
			}
			matches = append(matches, h)
		}
	}

	if len(matches) == 0 {
		msg := fmt.Sprintf("no matches for %q under %s", query, dir)
		if n := binary + unreadable + oversize; n > 0 {
			msg += fmt.Sprintf(" (%d file(s) were not searched: %d binary, %d oversize, %d unreadable)",
				n, binary, oversize, unreadable)
		}
		return &core.ToolResult{
			Content:           []core.Content{{Type: "text", Text: msg}},
			StructuredContent: map[string]any{"query": query, "dir": dir, "matches": []string{}, "total": 0},
		}
	}

	var b strings.Builder
	for i, m := range matches {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(m.String())
	}
	if truncated {
		fmt.Fprintf(&b, "\n\nshowing %d of %d match(es); narrow the query or raise limit", len(matches), total)
	}
	writeSkipped(&b, walked, binary, oversize, unreadable)

	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = m.String()
	}
	return &core.ToolResult{
		Content: []core.Content{{Type: "text", Text: b.String()}},
		StructuredContent: map[string]any{
			"query": query, "dir": dir, "matches": out, "total": total, "truncated": truncated,
		},
	}
}

// writeOmissions appends what a listing left out.
//
// Saying nothing here would be a bug. A capped list that does not say so reads
// as the complete contents of the directory. The caller then concludes that a
// file it was looking for does not exist.
func writeOmissions(b *strings.Builder, res walkResult, shown, total int, noun string) {
	if res.truncated {
		fmt.Fprintf(b, "\n\nshowing %d of %d %s(s); pass a narrower dir or raise limit", shown, total, noun)
	}
	if len(res.skippedDir) > 0 {
		fmt.Fprintf(b, "\n%d director%s skipped: %s", len(res.skippedDir),
			plural(len(res.skippedDir)), strings.Join(res.skippedDir, ", "))
	}
}

// writeSkipped appends what a search declined to read.
func writeSkipped(b *strings.Builder, walked walkResult, binary, oversize, unreadable int) {
	if n := binary + oversize + unreadable; n > 0 {
		fmt.Fprintf(b, "\n\n%d file(s) not searched: %d binary, %d over %d MiB, %d unreadable",
			n, binary, oversize, maxSearchFileSize>>20, unreadable)
	}
	if len(walked.skippedDir) > 0 {
		fmt.Fprintf(b, "\n%d director%s skipped: %s", len(walked.skippedDir),
			plural(len(walked.skippedDir)), strings.Join(walked.skippedDir, ", "))
	}
}

func plural(n int) string {
	if n == 1 {
		return "y was"
	}
	return "ies were"
}

// searchFile scans one file's content for the pattern, appending up to the
// remaining budget.
func searchFile(re *regexp.Regexp, p string, content []byte, budget int) []match {
	var out []match
	for i, line := range strings.Split(string(content), "\n") {
		if len(out) >= budget {
			break
		}
		if re.MatchString(line) {
			out = append(out, match{path: p, line: i + 1, text: line})
		}
	}
	return out
}
