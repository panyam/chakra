package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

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

// defaultMediaThreshold is the default cutoff for one media item, in decoded
// bytes. A provider charges an image by its pixels, not its bytes, so a
// screenshot under 1 MB stays inline and a vision model keeps seeing it.
// Bigger items bloat every request and the run log, so they go out of band.
const defaultMediaThreshold = 1 << 20

// defaultReadLimit bounds a read_tool_result window when the caller does
// not set limit. It is large enough to be useful, and small enough that
// the window doesn't re-inline the whole payload.
const defaultReadLimit = 4000

// maxReadChars bounds what one read_tool_result call returns, whatever limit
// the model passes. The result was offloaded to keep it out of the
// conversation, and a read that returns all of it puts it back (#826).
const maxReadChars = 20_000

// OffloadConfig tunes an OffloadingSource. The zero value is usable and
// gives the default threshold and preview.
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

	// MediaThreshold is the offload cutoff for one image, audio clip or
	// embedded blob, in decoded bytes. Zero means 1 MB, and a negative value
	// never offloads for media. A result goes out of band when its text
	// passes Threshold or any one media item passes MediaThreshold.
	MediaThreshold int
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
//
// A result is stored as JSON, and each of its images and files as a blob of
// its own (RunBlobs.PackResult).
type OffloadingSource struct {
	src   ToolSource
	blobs func(context.Context) RunBlobs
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

	// Part fetches one media item of the result, counted from 1 as the
	// stub lists them. It returns the item itself, so a vision model sees
	// the image. Offset, Limit and Pattern are ignored when Part is set.
	Part int `json:"part,omitempty"`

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

// maxGrepLine is how much of one line a search returns. A minified file is
// one line of a megabyte, so a cap on lines alone bounds nothing (#826).
const maxGrepLine = 500

// NewOffloadingSource wraps src and moves over-threshold results into blobs.
// It calls blobs for the current run each time it stores or reads one, so a
// caller that switches runs needs no new source. A nil blobs panics here
// rather than on the first big result.
func NewOffloadingSource(src ToolSource, blobs func(context.Context) RunBlobs, cfg OffloadConfig) *OffloadingSource {
	if blobs == nil {
		panic("agent: NewOffloadingSource needs a blobs func")
	}
	if cfg.Threshold == 0 {
		cfg.Threshold = defaultOffloadThreshold
	}
	if cfg.PreviewLen == 0 {
		cfg.PreviewLen = defaultOffloadPreview
	}
	if cfg.MediaThreshold == 0 {
		cfg.MediaThreshold = defaultMediaThreshold
	}
	o := &OffloadingSource{src: src, blobs: blobs, cfg: cfg, read: NewFuncSource()}
	// Neither step can fail for a fresh FuncSource, one unique name and a
	// fixed struct. Ignore the errors to keep the constructor total.
	def, _ := funcToolDef[readToolResultArgs](ReadToolResultName,
		"Fetch a previously offloaded tool result by its ref. Give offset+limit for a character window, or pattern (a regular expression) to return only matching lines. With pattern, add context=N to also get N lines either side of each match, which is how you see why something failed rather than only that it did. One call returns at most 20000 characters, and a search cuts a long line around its match. Give part=N to get the Nth image, audio clip or file the stub lists. Refs appear in tool-result stubs like [tool result 52KB, stored as res:ab12].",
		[]FuncOption{ReadOnly()})
	_ = o.read.AddToolFunc(def, o.callRead)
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
	media := mediaItems(res)
	if len(text) < threshold && !o.mediaOver(media) {
		return res, nil
	}
	ref, seen, err := o.blobs(ctx).putResult(ctx, res)
	if err != nil {
		return nil, fmt.Errorf("agent: offloading %q result: %w", name, err)
	}
	return &core.ToolResult{
		Content: []core.Content{{Type: "text", Text: o.stub(ref, text, res, media, seen)}},
	}, nil
}

// mediaItem is one image, audio clip or embedded blob in a result. index
// is its position in Content.
type mediaItem struct {
	index int
	mime  string
	size  int
}

// mediaItems lists a result's media items in Content order. The stub and
// read_tool_result's part both count them from 1 in this order.
func mediaItems(res *core.ToolResult) []mediaItem {
	var out []mediaItem
	for i, c := range res.Content {
		var mime, data string
		switch {
		case c.Data != "":
			mime, data = c.MimeType, c.Data
			if mime == "" {
				mime = c.Type
			}
		case c.Resource != nil && c.Resource.Blob != "":
			mime, data = c.Resource.MimeType, c.Resource.Blob
			if mime == "" {
				mime = "application/octet-stream"
			}
		default:
			continue
		}
		out = append(out, mediaItem{index: i, mime: mime, size: Part{Data: data}.Size()})
	}
	return out
}

// mediaOver reports whether any one media item reaches the media cutoff.
func (o *OffloadingSource) mediaOver(media []mediaItem) bool {
	if o.cfg.MediaThreshold < 0 {
		return false
	}
	for _, m := range media {
		if m.size >= o.cfg.MediaThreshold {
			return true
		}
	}
	return false
}

// partLines lists an offloaded result's media items for the stub, one line
// each, so the model can ask for one by number.
func partLines(ref string, media []mediaItem) string {
	if len(media) == 0 {
		return ""
	}
	var b strings.Builder
	for i, m := range media {
		fmt.Fprintf(&b, "\npart %d: %s, %s", i+1, m.mime, humanSize(m.size))
	}
	if len(media) == 1 {
		fmt.Fprintf(&b, "\ncall %s(ref=%q, part=1) to see it.", ReadToolResultName, ref)
	} else {
		fmt.Fprintf(&b, "\ncall %s(ref=%q, part=N) with N from 1 to %d to see one.", ReadToolResultName, ref, len(media))
	}
	return b.String()
}

// callRead decodes read_tool_result's arguments. A part read returns the
// media item itself, and every other read returns text.
func (o *OffloadingSource) callRead(ctx context.Context, args map[string]any) (*core.ToolResult, error) {
	var in readToolResultArgs
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("agent: encode args for %q: %w", ReadToolResultName, err)
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return errorToolResult(fmt.Sprintf("invalid arguments: %v", err)), nil
	}
	if in.Part != 0 {
		return o.readPart(ctx, in)
	}
	out, err := o.readToolResult(ctx, in)
	if err != nil {
		return errorToolResult(err.Error()), nil
	}
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: out}}}, nil
}

// readPart returns one media item of a stored result, after a text line
// that names it. A part the result doesn't have gets a plain answer, as an
// unknown ref does.
func (o *OffloadingSource) readPart(ctx context.Context, in readToolResultArgs) (*core.ToolResult, error) {
	text := func(s string) *core.ToolResult {
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: s}}}
	}
	res, found, err := o.stored(ctx, in.Ref)
	if err != nil {
		return errorToolResult(fmt.Sprintf("reading tool result %q: %v", in.Ref, err)), nil
	}
	if !found {
		return text(fmt.Sprintf("tool result %q is no longer available; re-run the tool if you still need it.", in.Ref)), nil
	}
	media := mediaItems(&res)
	if in.Part < 1 || in.Part > len(media) {
		return text(fmt.Sprintf("%s has %d part(s); part %d doesn't exist.", in.Ref, len(media), in.Part)), nil
	}
	m := media[in.Part-1]
	return &core.ToolResult{Content: []core.Content{
		{Type: "text", Text: fmt.Sprintf("part %d of %s: %s, %s", in.Part, in.Ref, m.mime, humanSize(m.size))},
		res.Content[m.index],
	}}, nil
}

// stub renders the model-visible placeholder that replaces an offloaded
// result. It shows the size, the ref, a leading preview, and the retrieval
// instruction. Imagine a model that re-reads a file it has already paged
// through. Without a hint it pages through the file again (#109). So when
// the run already had the result, the stub says so. It keeps the
// preview, since compaction can drop the first stub from the context, and
// sub-agents that share a store see each other's (#464).
//
// A result with media previews its text without the part notes, which say
// "not sent" and would mislead here. Its size counts the media, and a line
// per item says how to fetch it.
func (o *OffloadingSource) stub(ref, text string, res *core.ToolResult, media []mediaItem, seen bool) string {
	size := len(text)
	if len(media) > 0 {
		text, _ = toolResultContent(res)
		size = len(text)
		for _, m := range media {
			size += m.size
		}
	}
	return o.textStub(ref, text, size, seen) + partLines(ref, media)
}

// textStub renders the size, ref, preview and text-read instruction.
func (o *OffloadingSource) textStub(ref, text string, size int, seen bool) string {
	preview := text
	ellipsis := ""
	if len(preview) > o.cfg.PreviewLen {
		preview = preview[:o.cfg.PreviewLen]
		ellipsis = "…"
	}
	if seen {
		return fmt.Sprintf("[tool result %dB, stored as %s]\npreview: %s%s\nThis is identical to an earlier result stored under the same ref. If you already read it in this conversation, nothing has changed and you don't need to read it again. Otherwise call %s(ref=%q) — add offset+limit for a window, or pattern to grep.",
			size, ref, preview, ellipsis, ReadToolResultName, ref)
	}
	return fmt.Sprintf("[tool result %dB, stored as %s]\npreview: %s%s\ncall %s(ref=%q) for the full output — add offset+limit for a window, or pattern to grep (with context=N for the lines around each match).",
		size, ref, preview, ellipsis, ReadToolResultName, ref)
}

// stubHeader matches the first line of the stub that textStub writes.
var stubHeader = regexp.MustCompile(`^\[tool result \d+B, stored as (res:[0-9a-f]+)\]\n`)

// OffloadedRef returns the ref in res when res is the stub an OffloadingSource
// put in place of a big result. A surface uses it on a tool-end event to offer
// the full output.
//
// It reads the stub's text, and a tool could print the same text. So a match
// says that the session saw this ref, and doesn't prove that the result was
// offloaded.
func OffloadedRef(res *core.ToolResult) (ref string, ok bool) {
	if res == nil || len(res.Content) != 1 {
		return "", false
	}
	m := stubHeader.FindStringSubmatch(res.Content[0].Text)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// readToolResult serves a window or grep over an offloaded result. An
// unknown ref is a graceful (non-error) answer, since a stub can outlive
// its blob, and a model can mistype a ref.
func (o *OffloadingSource) readToolResult(ctx context.Context, in readToolResultArgs) (string, error) {
	res, found, err := o.stored(ctx, in.Ref)
	if err != nil {
		return "", fmt.Errorf("reading tool result %q: %w", in.Ref, err)
	}
	if !found {
		return fmt.Sprintf("tool result %q is no longer available; re-run the tool if you still need it.", in.Ref), nil
	}
	text := toolResultText(&res)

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
	end := min(offset+min(limit, maxReadChars), len(text))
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
//
// A long line is cut around its match (clipLine), and the whole result stops
// at maxReadChars.
func grepLines(lines []string, re *regexp.Regexp, ctx, limit int, ref, pattern string) string {
	if ctx < 0 {
		ctx = 0
	}
	if limit <= 0 {
		limit = defaultGrepMaxLines
	}

	var hits []int
	starts := make([]int, len(lines)) // each line's offset in the result
	for i, line := range lines {
		if i > 0 {
			starts[i] = starts[i-1] + len(lines[i-1]) + 1
		}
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
	shown, blocks, size := 0, 0, 0
	full := false
	for _, s := range spans {
		if shown+(s.end-s.start) > limit {
			break
		}
		if blocks > 0 {
			out = append(out, "--")
		}
		for i := s.start; i < s.end; i++ {
			line := clipLine(lines[i], re, starts[i])
			if size += len(line) + 1; size > maxReadChars {
				full = true
				break
			}
			out = append(out, line)
			shown++
		}
		if full {
			break
		}
		blocks++
	}
	if full {
		total := 0
		for _, s := range spans {
			total += s.end - s.start
		}
		out = append(out, fmt.Sprintf(
			"… %d more line(s) not shown, since a search returns at most %d chars; narrow the pattern.",
			total-shown, maxReadChars))
		return strings.Join(out, "\n")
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

// clipLine cuts a line longer than maxGrepLine to the part around re's first
// match, or to its start when it is a context line with no match. start is the
// line's offset in the result. The note gives the offset of the part shown, so
// the model can read on from there.
func clipLine(line string, re *regexp.Regexp, start int) string {
	if len(line) <= maxGrepLine {
		return line
	}
	from := 0
	if m := re.FindStringIndex(line); m != nil {
		// A match longer than the cut shows its start.
		from = m[0] - max(0, maxGrepLine-(m[1]-m[0]))/2
	}
	from = max(0, min(from, len(line)-maxGrepLine))
	to := from + maxGrepLine
	for from > 0 && !utf8.RuneStart(line[from]) {
		from--
	}
	for to < len(line) && !utf8.RuneStart(line[to]) {
		to--
	}
	return fmt.Sprintf("%s … (chars %d to %d of a line of %d chars; read more with offset=%d)",
		line[from:to], from, to, len(line), start+from)
}

// stored returns the full result under ref, with its media.
func (o *OffloadingSource) stored(ctx context.Context, ref string) (core.ToolResult, bool, error) {
	run := o.blobs(ctx)
	res, found, err := run.OffloadedResult(ctx, ref)
	if err != nil || !found {
		return res, false, err
	}
	full, err := run.UnpackResult(ctx, &res)
	if err != nil {
		return core.ToolResult{}, false, err
	}
	return *full, true, nil
}

// refDigits is how much of the hash a ref has, 48 bits. A model copies a ref
// into its next call, so it is short.
const refDigits = 12

// putResult stores res as JSON, with its media in blobs of their own, and
// returns its ref. The ref is the start of the JSON's hash, so equal results
// get one ref, and seen says that the run already had this one.
func (r RunBlobs) putResult(ctx context.Context, res *core.ToolResult) (ref string, seen bool, err error) {
	packed, err := r.PackResult(ctx, res)
	if err != nil {
		return "", false, err
	}
	raw, err := json.Marshal(packed)
	if err != nil {
		return "", false, err
	}
	hash := BlobHash(raw)
	ref = "res:" + strings.TrimPrefix(hash, blobHashPrefix)[:refDigits]
	got, err := r.Store.GetBlob(ctx, GetBlobRequest{RunID: r.RunID, Hash: hash})
	if err != nil {
		return "", false, err
	}
	if got.Found {
		return ref, true, got.Body.Close()
	}
	_, err = r.Store.PutBlob(ctx, PutBlobRequest{RunID: r.RunID, Body: bytes.NewReader(raw)})
	return ref, false, err
}

// OffloadedResult returns the full result that an OffloadingSource stored
// under ref, which OffloadedRef reads from a stub. Its media are still
// BlobData, and UnpackResult puts the bytes back. found is false for a ref
// this run doesn't have, including one that isn't a ref at all.
func (r RunBlobs) OffloadedResult(ctx context.Context, ref string) (res core.ToolResult, found bool, err error) {
	digits, ok := strings.CutPrefix(ref, "res:")
	if !ok || CheckBlobPrefix(blobHashPrefix+digits) != nil {
		return res, false, nil
	}
	at, err := r.Store.FindBlob(ctx, FindBlobRequest{RunID: r.RunID, Prefix: blobHashPrefix + digits})
	if err != nil || !at.Found {
		return res, false, err
	}
	got, err := r.Store.GetBlob(ctx, GetBlobRequest{RunID: r.RunID, Hash: at.Hash})
	if err != nil || !got.Found {
		return res, false, err
	}
	defer got.Body.Close()
	raw, err := io.ReadAll(got.Body)
	if err != nil {
		return res, false, err
	}
	var packed core.ToolResult
	if json.Unmarshal(raw, &packed) != nil || packed.Content == nil {
		return res, false, nil // the ref matched an image or a file
	}
	return packed, true, nil
}
