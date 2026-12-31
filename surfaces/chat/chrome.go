package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// mermaidJS is Mermaid as one script. surfaces/web/web/build.mjs builds it.
//
//go:embed browser/mermaid.js
var mermaidJS string

// chrome draws SVG and Mermaid with a hidden Chrome that is already on this
// machine. It starts on the first drawing, stays for the next ones, and ends
// with this process, since it exits when its pipe closes.
//
// A model writes the source, so the page is locked down. It has no network, and
// the drawing goes in an <img>, where a browser runs no script.
type chrome struct {
	path string

	mu   sync.Mutex
	conn *chromeConn
}

// findChrome returns the path of a Chrome or a relative of it, or "".
func findChrome() string {
	if runtime.GOOS == "windows" {
		return "" // Go can't give a child process the two extra pipes there
	}
	for _, p := range []string{
		"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
	} {
		if found, err := exec.LookPath(p); err == nil {
			return found
		}
	}
	return ""
}

// maxDrawing is the longest side of a drawing, in CSS pixels. The PNG has twice
// as many, so text is sharp.
const maxDrawing = 2000

const pageHTML = `<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'"><body style="margin:0">`

// showSVG puts an SVG in the page and returns its size. An SVG without a size of
// its own gets the one of its view box.
const showSVG = `(async (svg, dark, max) => {
  const img = new Image();
  img.src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(svg);
  await img.decode();
  const [, , vw, vh] = (/viewBox="([^"]+)"/.exec(svg)?.[1] ?? "").split(/[\s,]+/).map(Number);
  let w = vw || img.naturalWidth || 300, h = vh || img.naturalHeight || 150;
  const k = Math.min(1, max / Math.max(w, h));
  w = Math.max(1, Math.ceil(w * k)); h = Math.max(1, Math.ceil(h * k));
  Object.assign(img.style, { display: "block", width: w + "px", height: h + "px" });
  document.body.style.background = dark ? "#1e1e1e" : "#ffffff";
  document.body.replaceChildren(img);
  return [w, h];
})`

func (c *chrome) mermaid(ctx context.Context, source string, dark bool) ([]byte, error) {
	return c.draw(ctx, source, dark, true)
}

func (c *chrome) svg(ctx context.Context, source string, dark bool) ([]byte, error) {
	return c.draw(ctx, source, dark, false)
}

func (c *chrome) draw(ctx context.Context, source string, dark, mermaid bool) (png []byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		if c.conn, err = startChrome(c.path); err != nil {
			return nil, err
		}
	}
	// A drawing that hangs ends the browser, and the next one starts another.
	conn := c.conn
	stop := context.AfterFunc(ctx, conn.close)
	defer stop()
	png, err = conn.draw(source, dark, mermaid)
	if ctx.Err() != nil {
		err = errors.New("it took too long")
	}
	if ctx.Err() != nil || errors.Is(err, errChromeGone) {
		conn.close()
		c.conn = nil
	}
	return png, err
}

// close ends the browser.
func (c *chrome) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		c.conn.close()
		c.conn = nil
	}
}

// chromeConn is a running Chrome and the DevTools protocol over its pipe. One
// call runs at a time.
type chromeConn struct {
	cmd    *exec.Cmd
	in     *os.File
	out    *bufio.Reader
	id     int
	closed func()
}

var errChromeGone = errors.New("the browser stopped")

func startChrome(path string) (*chromeConn, error) {
	profile, err := os.MkdirTemp("", "agentchat-browser-")
	if err != nil {
		return nil, err
	}
	toChrome, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	out, fromChrome, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, "--headless=new", "--remote-debugging-pipe", "--user-data-dir="+profile,
		"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-background-networking", "--disable-sync",
		"--use-mock-keychain", "--host-resolver-rules=MAP * ~NOTFOUND", "about:blank")
	cmd.ExtraFiles = []*os.File{toChrome, fromChrome}
	err = cmd.Start()
	toChrome.Close()
	fromChrome.Close()
	c := &chromeConn{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 1<<16)}
	c.closed = sync.OnceFunc(func() {
		in.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		out.Close()
		_ = os.RemoveAll(filepath.Clean(profile))
	})
	if err != nil {
		c.close()
		return nil, fmt.Errorf("starting %s: %w", filepath.Base(path), err)
	}
	return c, nil
}

func (c *chromeConn) close() { c.closed() }

// call sends one command and reads until its answer.
func (c *chromeConn) call(session, method string, params any, result any) error {
	c.id++
	msg := map[string]any{"id": c.id, "method": method, "params": params}
	if session != "" {
		msg["sessionId"] = session
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if _, err := c.in.Write(append(raw, 0)); err != nil {
		return errChromeGone
	}
	for {
		raw, err := c.out.ReadBytes(0)
		if err != nil {
			return errChromeGone
		}
		var got struct {
			ID     int
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if json.Unmarshal(raw[:len(raw)-1], &got) != nil || got.ID != c.id {
			continue // an event
		}
		if got.Error != nil {
			return errors.New(got.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(got.Result, result)
	}
}

// eval runs an expression in the page and waits for its promise.
func (c *chromeConn) eval(session, expr string, value any) error {
	var got struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct {
			Text      string
			Exception struct{ Description string }
		}
	}
	if err := c.call(session, "Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true}, &got); err != nil {
		return err
	}
	if e := got.ExceptionDetails; e != nil {
		why, _, _ := strings.Cut(e.Exception.Description, "\n")
		if why == "" {
			why = e.Text
		}
		return errors.New(strings.TrimPrefix(why, "Error: "))
	}
	if value == nil {
		return nil
	}
	return json.Unmarshal(got.Result.Value, value)
}

// draw uses a new page each time, so one source can't affect the next.
func (c *chromeConn) draw(source string, dark, mermaid bool) ([]byte, error) {
	var target struct{ TargetID string }
	if err := c.call("", "Target.createTarget", map[string]any{"url": "about:blank"}, &target); err != nil {
		return nil, err
	}
	defer c.call("", "Target.closeTarget", map[string]any{"targetId": target.TargetID}, nil)
	var at struct{ SessionID string }
	if err := c.call("", "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &at); err != nil {
		return nil, err
	}
	s := at.SessionID
	var tree struct {
		FrameTree struct{ Frame struct{ ID string } }
	}
	if err := c.call(s, "Page.getFrameTree", map[string]any{}, &tree); err != nil {
		return nil, err
	}
	if err := c.call(s, "Page.setDocumentContent", map[string]any{"frameId": tree.FrameTree.Frame.ID, "html": pageHTML}, nil); err != nil {
		return nil, err
	}
	if mermaid {
		if err := c.eval(s, mermaidJS+";0", nil); err != nil {
			return nil, err
		}
		var svg string
		if err := c.eval(s, fmt.Sprintf("chakraMermaid(%s, %v)", js(source), dark), &svg); err != nil {
			return nil, err
		}
		source = svg
	}
	var size [2]float64
	if err := c.eval(s, fmt.Sprintf("%s(%s, %v, %d)", showSVG, js(source), dark, maxDrawing), &size); err != nil {
		return nil, err
	}
	var shot struct{ Data []byte }
	err := c.call(s, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true,
		"clip": map[string]any{"x": 0, "y": 0, "width": size[0], "height": size[1], "scale": 2}}, &shot)
	return shot.Data, err
}

// js is s as a JavaScript string.
func js(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
