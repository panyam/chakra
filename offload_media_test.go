package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// imageResult is a result holding a caption and one PNG of n decoded bytes,
// filled with fill so two images of one size can differ.
func imageResult(caption string, n int, fill byte) core.ToolResult {
	raw := make([]byte, n)
	for i := range raw {
		raw[i] = fill
	}
	return core.ToolResult{Content: []core.Content{
		{Type: "text", Text: caption},
		{Type: PartImage, MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(raw)},
	}}
}

func TestOffloadingSource_LargeImageIsOffloaded(t *testing.T) {
	o, _ := newOffloader(t, imageResult("screenshot", 2<<20, 1), OffloadConfig{})
	res := callDump(t, o)
	if len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("a 2 MB image should come back as a text stub, got %+v", res.Content)
	}
	stub := res.Content[0].Text
	if !strings.Contains(stub, "part 1: image/png, 2.0 MB") || !strings.Contains(stub, "part=1") {
		t.Fatalf("stub should name the part and how to fetch it:\n%s", stub)
	}
}

func TestOffloadingSource_SmallImageStaysInline(t *testing.T) {
	in := imageResult("screenshot", 60<<10, 1)
	o, _ := newOffloader(t, in, OffloadConfig{})
	res := callDump(t, o)
	if len(res.Content) != 2 || res.Content[1].Data != in.Content[1].Data {
		t.Fatalf("a 60 KB image should stay inline for a vision model, got %d items", len(res.Content))
	}
}

func TestOffloadingSource_NegativeMediaThresholdKeepsImagesInline(t *testing.T) {
	o, _ := newOffloader(t, imageResult("screenshot", 2<<20, 1), OffloadConfig{MediaThreshold: -1})
	if res := callDump(t, o); len(res.Content) != 2 {
		t.Fatalf("MediaThreshold -1 should keep the image inline, got %+v", res.Content)
	}
}

func TestOffloadingSource_LargeBlobResourceIsOffloaded(t *testing.T) {
	blob := base64.StdEncoding.EncodeToString(make([]byte, 2<<20))
	in := core.ToolResult{Content: []core.Content{{Type: "resource",
		Resource: &core.ResourceContent{URI: "file:///a.pdf", MimeType: "application/pdf", Blob: blob}}}}
	o, _ := newOffloader(t, in, OffloadConfig{})
	stub := toolResultText(callDump(t, o))
	if !strings.Contains(stub, "part 1: application/pdf, 2.0 MB") {
		t.Fatalf("a 2 MB embedded blob should be offloaded and named:\n%s", stub)
	}
}

func TestOffloadingSource_SameCaptionDifferentImagesGetDifferentRefs(t *testing.T) {
	ctx := context.Background()
	store := newMemBlobs()
	refs := map[string]bool{}
	for _, fill := range []byte{1, 2} {
		src := &scriptedSource{def: core.ToolDef{Name: "dump"}, result: imageResult("screenshot", 2<<20, fill)}
		res, err := NewOffloadingSource(src, store.run, OffloadConfig{}).Call(ctx, "dump", nil)
		if err != nil {
			t.Fatal(err)
		}
		stub := toolResultText(res)
		if strings.Contains(stub, "identical to an earlier result") {
			t.Fatalf("a different image was deduped into the first:\n%s", stub)
		}
		refs[extractRef(t, stub)] = true
	}
	if len(refs) != 2 {
		t.Fatalf("two different images share a ref: %v", refs)
	}
}

// The stored result has no base64, so a client can fetch the image by itself.
func TestOffloadingSource_MediaIsABlobOfItsOwn(t *testing.T) {
	in := imageResult("screenshot", 2<<20, 5)
	o, blobs := newOffloader(t, in, OffloadConfig{})
	callDump(t, o)
	raw, err := base64.StdEncoding.DecodeString(in.Content[1].Data)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := blobs.m[BlobHash(raw)]; !ok {
		t.Error("the image isn't a blob")
	}
	if n := blobs.count(); n != 2 {
		t.Errorf("%d blobs, want the result and its image", n)
	}
	for h, b := range blobs.m {
		if strings.Contains(string(b), in.Content[1].Data) {
			t.Errorf("%s has the image as base64", h)
		}
	}
}

func TestOffloadedResult_RefOfAnImageIsNotAResult(t *testing.T) {
	in := imageResult("screenshot", 2<<20, 5)
	o, blobs := newOffloader(t, in, OffloadConfig{})
	callDump(t, o)
	raw, _ := base64.StdEncoding.DecodeString(in.Content[1].Data)
	ref := "res:" + strings.TrimPrefix(BlobHash(raw), "sha256:")[:12]
	if res, found, err := blobs.run(context.Background()).OffloadedResult(context.Background(), ref); found || err != nil {
		t.Errorf("OffloadedResult = %+v, %v, %v", res, found, err)
	}
}

func TestReadToolResult_PartReturnsTheMedia(t *testing.T) {
	in := imageResult("screenshot", 2<<20, 7)
	o, _ := newOffloader(t, in, OffloadConfig{})
	ref := extractRef(t, toolResultText(callDump(t, o)))

	res, err := o.Call(context.Background(), ReadToolResultName, map[string]any{"ref": ref, "part": float64(1)})
	if err != nil {
		t.Fatal(err)
	}
	var img *core.Content
	for i := range res.Content {
		if res.Content[i].Type == PartImage {
			img = &res.Content[i]
		}
	}
	if img == nil || img.MimeType != "image/png" || img.Data != in.Content[1].Data {
		t.Fatalf("part=1 should return the stored image intact, got %+v", res.Content)
	}

	miss, err := o.Call(context.Background(), ReadToolResultName, map[string]any{"ref": ref, "part": float64(9)})
	if err != nil || miss.IsError {
		t.Fatalf("a missing part should be a plain answer: err=%v res=%+v", err, miss)
	}
	if !strings.Contains(toolResultText(miss), "has 1 part") {
		t.Fatalf("missing-part answer should say how many parts exist: %q", toolResultText(miss))
	}
}

func TestReadToolResult_PartReachesTheModelAsAPart(t *testing.T) {
	in := imageResult("screenshot", 2<<20, 3)
	o, _ := newOffloader(t, in, OffloadConfig{})
	ref := extractRef(t, toolResultText(callDump(t, o)))

	p := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: ReadToolResultName,
			Args: core.NewRawJSON(json.RawMessage(`{"ref":"` + ref + `","part":1}`))}}},
		StubTurn{Text: "ok"})
	r, err := NewRunner(RunnerConfig{Provider: p, Tools: o})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	reqs := p.Requests()
	msgs := reqs[len(reqs)-1].Messages
	got := msgs[len(msgs)-1]
	if got.Role != RoleTool || len(got.Parts) != 1 || got.Parts[0].Data != in.Content[1].Data {
		t.Fatalf("the fetched image should reach the provider as a Part: %+v", got.Parts)
	}
}

func TestOffloadingSource_LongTextDifferentImagesGetDifferentRefs(t *testing.T) {
	ctx := context.Background()
	store := newMemBlobs()
	caption := strings.Repeat("log line\n", 1000)
	var refs []string
	for _, fill := range []byte{1, 2} {
		src := &scriptedSource{def: core.ToolDef{Name: "dump"}, result: imageResult(caption, 60<<10, fill)}
		res, err := NewOffloadingSource(src, store.run, OffloadConfig{}).Call(ctx, "dump", nil)
		if err != nil {
			t.Fatal(err)
		}
		refs = append(refs, extractRef(t, toolResultText(res)))
	}
	if refs[0] == refs[1] {
		t.Fatalf("long text with two different images shares ref %s, so the second image is lost", refs[0])
	}
}
