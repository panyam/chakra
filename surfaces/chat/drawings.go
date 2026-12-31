package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
)

// drawings turns a source, such as a Mermaid diagram, into a PNG. A command
// from --draw goes first, and Chrome draws mermaid and svg otherwise. To add a
// language, add a drawer to newDrawings.
type drawings struct {
	drawers map[string]drawer
	dark    bool

	mu    sync.Mutex
	done  map[string]drawing
	fails int // in a row, that weren't about the source
}

type drawer func(ctx context.Context, source string, dark bool) ([]byte, error)

type drawing struct {
	png []byte
	err error
}

const (
	drawTime = 15 * time.Second
	// maxFails turns drawing off when the tool for it doesn't work, so the
	// session isn't held up each time.
	maxFails = 2
)

// newDrawings takes --draw's values, such as "dot=dot -Tpng {in} -o {out}".
func newDrawings(commands []string, chromePath string, dark bool) (*drawings, error) {
	d := &drawings{drawers: map[string]drawer{}, dark: dark, done: map[string]drawing{}}
	if chromePath != "" {
		c := &chrome{path: chromePath}
		d.drawers["mermaid"], d.drawers["svg"] = c.mermaid, c.svg
	}
	for _, c := range commands {
		lang, line, _ := strings.Cut(c, "=")
		args := strings.Fields(line)
		if lang = strings.ToLower(strings.TrimSpace(lang)); lang == "" || len(args) == 0 || !strings.Contains(line, "{in}") || !strings.Contains(line, "{out}") {
			return nil, fmt.Errorf("agentchat: --draw needs a language and a command with {in} and {out}, such as dot='dot -Tpng {in} -o {out}', not %q", c)
		}
		d.drawers[lang] = command(args)
	}
	return d, nil
}

// command runs a program that reads {in} and writes a PNG to {out}. No shell
// runs, and the source is only in the file.
func command(args []string) drawer {
	return func(ctx context.Context, source string, _ bool) ([]byte, error) {
		dir, err := os.MkdirTemp("", "agentchat-draw-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		in, out := filepath.Join(dir, "in.txt"), filepath.Join(dir, "out.png")
		if err := os.WriteFile(in, []byte(source), 0o600); err != nil {
			return nil, err
		}
		fill := strings.NewReplacer("{in}", in, "{out}", out)
		run := make([]string, len(args))
		for i, a := range args {
			run[i] = fill.Replace(a)
		}
		cmd := exec.CommandContext(ctx, run[0], run[1:]...)
		cmd.WaitDelay = time.Second
		if said, err := cmd.CombinedOutput(); err != nil {
			if line, _, _ := strings.Cut(strings.TrimSpace(string(said)), "\n"); line != "" {
				err = errors.New(line)
			}
			return nil, err
		}
		return os.ReadFile(out)
	}
}

func (d *drawings) can(lang string) bool { return d != nil && d.drawers[lang] != nil }

// draw returns the PNG of source. The second time it is the first one's answer.
func (d *drawings) draw(ctx context.Context, lang, source string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	key := lang + " " + agent.BlobHash([]byte(source))
	if got, ok := d.done[key]; ok {
		return got.png, got.err
	}
	if d.fails >= maxFails {
		return nil, errors.New("drawing is off, because it failed before")
	}
	ctx, cancel := context.WithTimeout(ctx, drawTime)
	defer cancel()
	png, err := d.drawers[lang](ctx, source, d.dark)
	if err != nil && (ctx.Err() != nil || errors.Is(err, errChromeGone) || errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound)) {
		d.fails++
	} else {
		d.fails = 0
	}
	d.done[key] = drawing{png, err}
	return png, err
}
