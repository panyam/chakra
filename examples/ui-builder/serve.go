package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/practice"
	"github.com/panyam/mcpkit/core"
)

//go:embed page.html
var pageHTML string

// demo is the screen as a page. A person asks the agent for changes and edits
// the same screen by hand, also while the agent works.
type demo struct {
	doc      *doc
	app      *host.App
	requests []request
	ctx      context.Context

	mu   sync.Mutex
	busy bool
	log  []logLine
	// moved is closed and replaced on every change, to wake the watchers.
	moved chan struct{}
}

type logLine struct {
	Who  string `json:"who"` // "you", "agent", "user edit" or "look"
	Text string `json:"text"`
}

// state is what the page shows, sent whole on every change.
type state struct {
	HTML string    `json:"html"`
	Tree *node     `json:"tree"`
	Busy bool      `json:"busy"`
	Log  []logLine `json:"log"`
}

func newDemo(ctx context.Context, model agent.Provider, look lookConfig, requests []request) (*demo, error) {
	s := &demo{doc: newDoc(), requests: requests, ctx: ctx, moved: make(chan struct{})}
	s.doc.changed = func() { s.update(func() {}) }
	tools, err := docTools(s.doc)
	if err != nil {
		return nil, err
	}
	ext, err := look.extension(s.doc, func(res practice.Result, _ error) {
		if found, _, _ := strings.Cut(res.Report, "\n"); found != "" {
			s.note("look", found)
		}
	})
	if err != nil {
		return nil, err
	}
	s.app, err = newApp(model, loggedTools{tools, s}, host.WithStepStages(tools.StepStage()), host.WithExtension(ext))
	if err != nil {
		return nil, err
	}
	go func() {
		for ev := range s.app.Subscribe(ctx) {
			if ev.Kind == host.HostTurnDone && ev.Result != nil {
				s.note("agent", ev.Result.Text)
				for _, why := range ev.Result.Unverified {
					s.note("look", "unverified: "+why)
				}
			}
		}
	}()
	return s, nil
}

// loggedTools writes each of the agent's edits to the page's log.
type loggedTools struct {
	agent.ToolSource
	s *demo
}

func (l loggedTools) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	res, err := l.ToolSource.Call(ctx, name, args)
	var held *agent.FreeResultError
	switch {
	case errors.As(err, &held):
		l.s.note("agent", "held back: "+held.Text)
	case name != readTree && err == nil:
		l.s.note("agent", res.Content[0].Text)
	}
	return res, err
}

// update changes the demo's state and wakes every watcher.
func (s *demo) update(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
	close(s.moved)
	s.moved = make(chan struct{})
}

func (s *demo) note(who, text string) {
	s.update(func() { s.log = append(s.log, logLine{who, text}) })
}

// now is the current state, and a channel that closes when it changes.
func (s *demo) now() (state, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	root := s.doc.snapshot()
	return state{HTML: renderScreen(root), Tree: root, Busy: s.busy, Log: append([]logLine{}, s.log...)}, s.moved
}

// handler serves the page. Another site's page can't post to it.
func (s *demo) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("POST /ask", s.ask)
	mux.HandleFunc("POST /edit", s.edit)
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *demo) page(w http.ResponseWriter, _ *http.Request) {
	type propInfo struct {
		Kind  propKind `json:"kind"`
		OneOf []string `json:"oneOf,omitempty"`
	}
	type typeInfo struct {
		Container bool                `json:"container"`
		Props     map[string]propInfo `json:"props"`
	}
	types := map[string]typeInfo{}
	for name, c := range catalog {
		ti := typeInfo{Container: c.container, Props: map[string]propInfo{}}
		for p, def := range c.props {
			ti.Props[p] = propInfo{def.kind, def.oneOf}
		}
		types[name] = ti
	}
	var says []string
	for _, r := range s.requests {
		says = append(says, r.say)
	}
	// json.Marshal escapes <, so the data can't close the script tag.
	data, err := json.Marshal(map[string]any{"catalog": types, "requests": says})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, strings.NewReplacer("/*PREVIEW_CSS*/", previewCSS, "/*DATA*/null", string(data)).Replace(pageHTML))
}

// events streams the state, whole, each time it changes.
func (s *demo) events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	for {
		st, moved := s.now()
		raw, err := json.Marshal(st)
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil || rc.Flush() != nil {
			return
		}
		select {
		case <-moved:
		case <-r.Context().Done():
			return
		case <-s.ctx.Done():
			return
		}
	}
}

func (s *demo) ask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Say string `json:"say"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.Say) == "" {
		http.Error(w, "say what you want", http.StatusBadRequest)
		return
	}
	started := false
	s.update(func() {
		if !s.busy {
			s.busy, started = true, true
			s.log = append(s.log, logLine{"you", in.Say})
			s.doc.requested()
		}
	})
	if !started {
		http.Error(w, "the agent is still working", http.StatusConflict)
		return
	}
	go func() {
		err := s.app.RunTurn(s.ctx, in.Say)
		s.update(func() {
			s.busy = false
			if err != nil {
				s.log = append(s.log, logLine{"agent", "stopped: " + err.Error()})
			}
		})
	}()
	w.WriteHeader(http.StatusAccepted)
}

// edit applies the user's own edit at once, with no model call.
func (s *demo) edit(w http.ResponseWriter, r *http.Request) {
	var e edit
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	e.Base = ""
	if err := s.doc.apply(byUser, e); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.note("user edit", e.String())
	w.WriteHeader(http.StatusNoContent)
}

func serve(addr, name string, model agent.Provider, look lookConfig, requests []request) error {
	s, err := newDemo(context.Background(), model, look, requests)
	if err != nil {
		return err
	}
	defer s.app.Close()
	log.Printf("ui-builder on %s: open http://%s/", name, addr)
	return http.ListenAndServe(addr, s.handler())
}
