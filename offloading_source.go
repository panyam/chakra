package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/panyam/mcpkit/core"
)

// ReadToolResultName is the reserved tool name OffloadingSource injects
// so the model can fetch an offloaded result. A wrapped source that also
// exposes this name is shadowed by the offloader's handler.
const ReadToolResultName = "read_tool_result"

// defaultOffloadThreshold is the default offload cutoff. A successful tool
// result is offloaded when its model-visible size is at or above it. The
// size is measured in bytes of flattened result text. 4 KB keeps ordinary
// results inline and still catches the file dumps and long stdout that
// actually bloat context.
const defaultOffloadThreshold = 4096

// defaultOffloadPreview is the number of leading characters of the
// flattened result that the stub shows inline. The model can often act on
// that preview without a read_tool_result round-trip at all.
const defaultOffloadPreview = 400

// defaultReadLimit bounds a read_tool_result window when the caller does
// not set limit. It is large enough to be useful, and small enough that
// the window doesn't re-inline the whole payload.
const defaultReadLimit = 4000

// OffloadConfig tunes an OffloadingSource. The zero value is usable and
// gives the default threshold and preview. Store is the only required
// input, and the constructor takes it as an argument.
type OffloadConfig struct {
	// Threshold is the offload cutoff in bytes of flattened result text.
	// Zero means 4096 bytes. Results below it inline
	// unchanged.
	Threshold int

	// PreviewLen sets how many leading characters appear in the stub. Zero
	// means 400.
	PreviewLen int

	// PerToolThreshold overrides Threshold for named tools. An entry with
	// value <= 0 keeps that tool's results inline, whatever their size. It
	// is the escape hatch for a tool when the model must always see its
	// full output verbatim.
	PerToolThreshold map[string]int
}

// OffloadingSource wraps a ToolSource and moves large successful tool
// results out of band. It stores each one and puts a compact stub in the
// conversation instead. A read_tool_result tool fetches the detail on
// demand, which is the "just in time context" pattern. It composes exactly
// like FilterSource. Put it around the aggregate MultiSource and hand the
// result to the Runner. The Runner doesn't change, because the stub is a
// normal ToolResult. The RoleTool message, the tool-end event, and the
// persisted log all contain the stub. So the log matches what the model
// actually saw.
//
// Only successful results are offloaded, and IsError results are kept
// inline. Errors are usually short, and truncating one is worse than
// keeping it. The stored blob keeps the full result, including
// StructuredContent. The stub is text-only.
type OffloadingSource struct {
	src   ToolSource
	store ToolResultStore
	cfg   OffloadConfig
	read  *FuncSource
}

// readToolResultArgs is the read_tool_result input. Offset/Limit take a
// character window over the flattened result; Pattern greps it line by
// line (a Go regexp). Querying *into* a huge output beats paging the whole
// thing back.
type readToolResultArgs struct {
	Ref     string `json:"ref"`
	Offset  int    `json:"offset,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	Pattern string `json:"pattern,omitempty"`

	// Context keeps N lines either side of each Pattern match, like
	// grep -C. Ignored when Pattern is empty.
	//
	// It is two-sided, with no separate before and after knobs. A caller
	// greps for a line it can name, and that line often doesn't hold the
	// information. Imagine a caller grepping for the "--- FAIL" marker.
	// `go test -v` prints the assertion ABOVE that marker, and plain
	// `go test` prints it BELOW. So the caller needs the opposite side in
	// the two cases, and it can't tell which case it is looking at. One
	// knob that always reaches the detail beats two that need knowledge
	// the caller doesn't have.
	Context int `json:"context,omitempty"`
}

// defaultGrepMaxLines bounds how many lines a Pattern read returns when
// Limit does not. Grep used to return every match, however many there
// were. With a big transcript and a loose pattern, that re-inlined the
// whole payload, and offloading exists to avoid exactly that.
const defaultGrepMaxLines = 200

// NewOffloadingSource wraps src, offloading over-threshold results into
// store. Store is required; a nil store panics at construction rather
// than silently dropping results at call time.
func NewOffloadingSource(src ToolSource, store ToolResultStore, cfg OffloadConfig) *OffloadingSource {
	if store == nil {
		panic("agent: NewOffloadingSource requires a non-nil ToolResultStore")
	}
	if cfg.Threshold == 0 {
		cfg.Threshold = defaultOffloadThreshold
	}
	if cfg.PreviewLen == 0 {
		cfg.PreviewLen = defaultOffloadPreview
	}
	o := &OffloadingSource{src: src, store: store, cfg: cfg, read: NewFuncSource()}
	// Registration cannot fail for a fresh FuncSource with one unique
	// name. Ignore the error to keep the constructor total.
	_ = AddFunc(o.read, ReadToolResultName,
		"Fetch a previously offloaded tool result by its ref. Give offset+limit for a character window, or pattern (a regular expression) to return only matching lines. With pattern, add context=N to also get N lines either side of each match, which is how you see why something failed rather than only that it did. Refs appear in tool-result stubs like [tool result 52KB, stored as res:ab12].",
		o.readToolResult, ReadOnly())
	return o
}

// Tools lists the wrapped source's tools plus read_tool_result. The read
// tool is always offered while offloading is active, since a stub can
// appear on any call.
func (o *OffloadingSource) Tools(ctx context.Context) ([]core.ToolDef, error) {
	defs, err := o.src.Tools(ctx)
	if err != nil {
		return nil, err
	}
	readDefs, _ := o.read.Tools(ctx)
	return append(defs, readDefs...), nil
}

// Call routes read_tool_result to the offloader's own handler and every
// other name to the wrapped source, offloading the result when it is a
// successful over-threshold payload.
func (o *OffloadingSource) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	if name == ReadToolResultName {
		return o.read.Call(ctx, name, args)
	}
	res, err := o.src.Call(ctx, name, args)
	if err != nil || res == nil {
		return res, err
	}
	return o.maybeOffload(ctx, name, res)
}

// maybeOffload stores an over-threshold successful result and returns the
// stub; otherwise it returns the result unchanged.
func (o *OffloadingSource) maybeOffload(ctx context.Context, name string, res *core.ToolResult) (*core.ToolResult, error) {
	if res.IsError {
		return res, nil
	}
	threshold := o.cfg.Threshold
	if t, ok := o.cfg.PerToolThreshold[name]; ok {
		if t <= 0 {
			return res, nil // pinned inline
		}
		threshold = t
	}
	text := toolResultText(res)
	if len(text) < threshold {
		return res, nil
	}
	ref := contentRef(text)
	got, err := o.store.GetToolResult(ctx, GetToolResultRequest{Ref: ref})
	seen := err == nil && got.Found
	if !seen {
		if _, err := o.store.PutToolResult(ctx, PutToolResultRequest{Ref: ref, Result: *res}); err != nil {
			return nil, fmt.Errorf("agent: offloading %q result: %w", name, err)
		}
	}
	return &core.ToolResult{
		Content: []core.Content{{Type: "text", Text: o.stub(ref, text, seen)}},
	}, nil
}

// stub renders the model-visible placeholder that replaces an offloaded
// result. It shows the size, the ref, a leading preview, and the retrieval
// instruction. Imagine a model that re-reads a file it has already paged
// through. Without a hint it pages through the file again (#109). So when
// the store already held the result, the stub says so. It keeps the
// preview, since a store shared across conversations shows the repeat
// stub to a conversation that never saw the first (#464).
func (o *OffloadingSource) stub(ref, text string, seen bool) string {
	preview := text
	ellipsis := ""
	if len(preview) > o.cfg.PreviewLen {
		preview = preview[:o.cfg.PreviewLen]
		ellipsis = "…"
	}
	if seen {
		return fmt.Sprintf("[tool result %dB, stored as %s]\npreview: %s%s\nThis is identical to an earlier result stored under the same ref. If you already read it in this conversation, nothing has changed and you don't need to read it again. Otherwise call %s(ref=%q) — add offset+limit for a window, or pattern to grep.",
			len(text), ref, preview, ellipsis, ReadToolResultName, ref)
	}
	return fmt.Sprintf("[tool result %dB, stored as %s]\npreview: %s%s\ncall %s(ref=%q) for the full output — add offset+limit for a window, or pattern to grep (with context=N for the lines around each match).",
		len(text), ref, preview, ellipsis, ReadToolResultName, ref)
}

// readToolResult serves a window or grep over an offloaded result. An
// unknown ref is a graceful (non-error) answer, since a stub can outlive
// its blob once a backend evicts it.
func (o *OffloadingSource) readToolResult(ctx context.Context, in readToolResultArgs) (string, error) {
	resp, err := o.store.GetToolResult(ctx, GetToolResultRequest{Ref: in.Ref})
	if err != nil {
		return "", fmt.Errorf("reading tool result %q: %w", in.Ref, err)
	}
	if !resp.Found {
		return fmt.Sprintf("tool result %q is no longer available (expired or evicted); re-run the tool if you still need it.", in.Ref), nil
	}
	text := toolResultText(&resp.Result)

	if in.Pattern != "" {
		re, err := regexp.Compile(in.Pattern)
		if err != nil {
			return "", fmt.Errorf("invalid pattern %q: %w", in.Pattern, err)
		}
		return grepLines(strings.Split(text, "\n"), re, in.Context, in.Limit, in.Ref, in.Pattern), nil
	}

	offset := in.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= len(text) {
		return fmt.Sprintf("offset %d is past the end of %s (%d chars).", offset, in.Ref, len(text)), nil
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultReadLimit
	}
	end := offset + limit
	if end > len(text) {
		end = len(text)
	}
	window := text[offset:end]
	if end < len(text) {
		window += fmt.Sprintf("\n… (%d more chars; call again with offset=%d)", len(text)-end, end)
	}
	return window, nil
}

// grepLines returns the lines matching re and widens each by ctx lines on
// both sides. It merges overlapping windows and puts "--" between blocks
// that are not contiguous. grep uses the same separator for the same
// reason. Without it, two distant failures read as one.
//
// The result is bounded. limit caps the lines returned and defaults to
// 200. The result says what got cut instead of dropping it
// silently. A caller that can't tell a complete answer from a truncated one
// will read a truncated answer as complete.
func grepLines(lines []string, re *regexp.Regexp, ctx, limit int, ref, pattern string) string {
	if ctx < 0 {
		ctx = 0
	}
	if limit <= 0 {
		limit = defaultGrepMaxLines
	}

	var hits []int
	for i, line := range lines {
		if re.MatchString(line) {
			hits = append(hits, i)
		}
	}
	if len(hits) == 0 {
		return fmt.Sprintf("no lines in %s match %q.", ref, pattern)
	}

	// Widen each hit, then merge. Ranges are half-open [start, end).
	type span struct{ start, end int }
	var spans []span
	for _, h := range hits {
		s := span{start: max(0, h-ctx), end: min(len(lines), h+ctx+1)}
		// Merge when this span touches or overlaps the previous one.
		// Touching counts: there is no gap to mark with a separator.
		if n := len(spans); n > 0 && s.start <= spans[n-1].end {
			if s.end > spans[n-1].end {
				spans[n-1].end = s.end
			}
			continue
		}
		spans = append(spans, s)
	}

	var out []string
	shown, blocks := 0, 0
	for _, s := range spans {
		if shown+(s.end-s.start) > limit {
			break
		}
		if blocks > 0 {
			out = append(out, "--")
		}
		out = append(out, lines[s.start:s.end]...)
		shown += s.end - s.start
		blocks++
	}

	// Every block over the limit is reported, including the case where
	// even the first one does not fit.
	if blocks < len(spans) {
		var hidden int
		for _, s := range spans[blocks:] {
			hidden += s.end - s.start
		}
		out = append(out, fmt.Sprintf(
			"… %d more matching line(s) in %d more block(s) not shown (limit %d); narrow the pattern or raise limit.",
			hidden, len(spans)-blocks, limit))
	}
	return strings.Join(out, "\n")
}

// contentRef names a stored result by its content. Re-reading an unchanged
// file stores the same output twice, and both copies get one ref. So the
// second stub can say the result was seen before. The ref uses 48 bits of
// SHA-256, the same width ext/files uses for its file hashes. That is
// enough that two different results in one store don't collide by accident.
func contentRef(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "res:" + hex.EncodeToString(sum[:6])
}
