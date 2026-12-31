package main

import (
	"bytes"
	"context"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// These need a Chrome. CI's machine has one, and CHROME_TESTS=1 makes a missing
// one a failure.
func testChrome(t *testing.T) *chrome {
	t.Helper()
	path := findChrome()
	if path == "" {
		if os.Getenv("CHROME_TESTS") != "" {
			t.Fatal("no Chrome on this machine")
		}
		t.Skip("no Chrome on this machine")
	}
	c := &chrome{path: path}
	t.Cleanup(c.close)
	return c
}

func TestChromeDraws(t *testing.T) {
	c := testChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	size := func(raw []byte, err error) (w, h int) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		im, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return im.Bounds().Dx(), im.Bounds().Dy()
	}
	if w, h := size(c.svg(ctx, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 40"><rect width="100" height="40" fill="red"/></svg>`, false)); w != 200 || h != 80 {
		t.Errorf("the SVG is %d by %d, want 200 by 80", w, h)
	}
	if w, h := size(c.mermaid(ctx, "flowchart TD\n A[Start] --> B{Ok?}\n B --> C[End]", true)); w < 100 || h < 200 {
		t.Errorf("the flowchart is %d by %d", w, h)
	}
	if w, _ := size(c.mermaid(ctx, "sequenceDiagram\n A->>B: hi", false)); w < 100 {
		t.Errorf("the sequence diagram is %d wide", w)
	}
	if _, err := c.mermaid(ctx, "flowchart TD\n A[", false); err == nil {
		t.Error("a broken diagram drew")
	}
	if w, _ := size(c.svg(ctx, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 90000 10"></svg>`, false)); w != 2*maxDrawing {
		t.Errorf("a huge SVG is %d wide", w)
	}
}

// A source from a model can't reach another server or run a script.
func TestADrawingHasNoNetwork(t *testing.T) {
	c := testChrome(t)
	asked := make(chan string, 10)
	ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { asked <- r.URL.Path }))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><image href="URL/image" width="9" height="9"/><style>@import url("URL/css");</style><script>fetch("URL/script")</script></svg>`
	if _, err := c.svg(ctx, strings.ReplaceAll(svg, "URL", ts.URL), false); err != nil {
		t.Fatal(err)
	}
	_, _ = c.mermaid(ctx, strings.ReplaceAll("flowchart TD\n A[\"<img src='URL/label'>\"] --> B\n click B \"URL/click\"\n style A fill:url(URL/style)", "URL", ts.URL), false)
	select {
	case p := <-asked:
		t.Errorf("the drawing asked for %s", p)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestAStuckBrowserIsReplaced(t *testing.T) {
	c := testChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if _, err := c.svg(ctx, "<svg/>", false); err == nil {
		t.Fatal("no error after the time was up")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel2()
	if _, err := c.svg(ctx2, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 9 9"/>`, false); err != nil {
		t.Error(err)
	}
}
