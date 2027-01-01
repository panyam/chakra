package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/practice"
)

// looksRight is the practice's name.
const looksRight = "screen-looks-right"

// lookConfig is who looks at the screen when the agent says it's done. The
// zero value means nobody does.
type lookConfig struct {
	take  func(ctx context.Context, root *node) (agent.Part, error)
	judge agent.Provider
}

// liveLook takes a screenshot with Chrome, and m judges it.
func liveLook(m agent.Provider) lookConfig { return lookConfig{take: chromeShot, judge: m} }

// scriptedLook needs no browser and no model. The picture is the screen as
// JSON, and the judge counts what is in each row. So it checks the wiring, and
// says nothing about what a vision model notices.
func scriptedLook() lookConfig {
	return lookConfig{
		take: func(_ context.Context, root *node) (agent.Part, error) {
			raw, err := json.Marshal(root)
			return agent.Part{Type: agent.PartImage, MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(raw)}, err
		},
		judge: rowCounter{},
	}
}

// extension is the check as a host extension. It runs when the agent changed
// the screen in this turn. seen gets what each look found.
func (c lookConfig) extension(d *doc, seen func(practice.Result, error)) (host.Extension, error) {
	check, err := practice.Screenshot(practice.ScreenshotConfig{
		Take:  func(ctx context.Context) (agent.Part, error) { return c.take(ctx, d.snapshot()) },
		Judge: c.judge,
	})
	if err != nil {
		return nil, err
	}
	hook, err := practice.Practice{
		Name: looksRight,
		Check: practice.IfChanged(
			func(context.Context) (bool, error) { return d.agentChanged(), nil },
			func(ctx context.Context, info agent.TurnEndInfo) (practice.Result, error) {
				res, err := check(ctx, info)
				seen(res, err)
				return res, err
			}),
		MaxRefusals: 2,
	}.Hook()
	if err != nil {
		return nil, err
	}
	return looker{hook: hook}, nil
}

type looker struct {
	host.BaseExtension
	hook agent.TurnEndHook
}

func (looker) Name() string                        { return looksRight }
func (l looker) TurnEndHooks() []agent.TurnEndHook { return []agent.TurnEndHook{l.hook} }

// rowFits is how many components the scripted judge lets a row hold.
const rowFits = 5

// rowCounter is the scripted judge.
type rowCounter struct{}

func (rowCounter) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Media: []string{agent.PartImage}}
}

func (rowCounter) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return nil, errors.New("the scripted judge only answers whole")
}

func (rowCounter) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	raw, err := base64.StdEncoding.DecodeString(req.Messages[0].Parts[0].Data)
	if err != nil {
		return nil, err
	}
	var root node
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	answer := `{"evidence":"","crosses":"","covered":""}`
	if label := root.fullRow(); label != "" {
		answer = fmt.Sprintf(`{"evidence":"","crosses":%q,"covered":""}`, label)
	}
	return chakratest.NewStubProvider(chakratest.StubTurn{Text: answer}).Generate(ctx, req)
}

// fullRow is the label of the last component in the first row that holds more
// than rowFits.
func (n *node) fullRow() string {
	if n.Type == "Row" && len(n.Children) > rowFits {
		label, _ := n.Children[len(n.Children)-1].Props["label"].(string)
		return label
	}
	for _, k := range n.Children {
		if label := k.fullRow(); label != "" {
			return label
		}
	}
	return ""
}

// chromeShot renders the screen and takes its picture with an installed
// Chrome. Set CHROME to use another one.
func chromeShot(ctx context.Context, root *node) (agent.Part, error) {
	bin, err := findChrome()
	if err != nil {
		return agent.Part{}, err
	}
	dir, err := os.MkdirTemp("", "ui-builder-")
	if err != nil {
		return agent.Part{}, err
	}
	defer os.RemoveAll(dir)
	page, png := filepath.Join(dir, "screen.html"), filepath.Join(dir, "screen.png")
	const putHeight = "<script>document.body.dataset.height = document.documentElement.scrollHeight</script>"
	if err := os.WriteFile(page, []byte(previewPage(root)+putHeight), 0o600); err != nil {
		return agent.Part{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	chrome := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, bin, append([]string{"--headless=new", "--disable-gpu", "--hide-scrollbars", "--no-first-run",
			"--user-data-dir=" + filepath.Join(dir, "profile")}, append(args, "file://"+page)...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("%s: %w: %.300s", filepath.Base(bin), err, stderr.String())
		}
		return out, nil
	}
	// Chrome's picture is as tall as its window, and a part below it would look
	// cut off. So the first run measures the page.
	dom, err := chrome("--window-size=800,200", "--dump-dom")
	if err != nil {
		return agent.Part{}, err
	}
	height := pageHeight.FindSubmatch(dom)
	if height == nil {
		return agent.Part{}, errors.New("the page didn't give its height")
	}
	if _, err := chrome("--window-size=800,"+string(height[1]), "--screenshot="+png); err != nil {
		return agent.Part{}, err
	}
	raw, err := os.ReadFile(png)
	if err != nil {
		return agent.Part{}, err
	}
	return agent.Part{Type: agent.PartImage, MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(raw)}, nil
}

var pageHeight = regexp.MustCompile(`data-height="(\d+)"`)

func findChrome() (string, error) {
	if bin := os.Getenv("CHROME"); bin != "" {
		return bin, nil
	}
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"} {
		if bin, err := exec.LookPath(name); err == nil {
			return bin, nil
		}
	}
	return "", errors.New("no Chrome found. Install it, or set CHROME to its path")
}

// agentChanged reports whether the agent changed the screen since the user's
// latest request.
func (d *doc) agentChanged() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.ContainsFunc(d.changes[d.asked:], func(c agent.DocChange) bool { return c.By == agent.DocAuthorAgent })
}
