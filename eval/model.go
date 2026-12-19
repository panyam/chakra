package eval

import agent "github.com/panyam/chakra"

// Model is what a suite or a ladder runs on: a provider, the name its usage
// is counted under, and prices for that name. Prices is nil when the price is
// unknown. surfaces.LiveModel builds one from a connection in an agentchat
// profile, and a test builds one around a scripted provider.
//
// Repeats runs every case that many times, and a table shows each step's
// mean pass with its lowest and highest run. Zero or one runs each case
// once.
type Model struct {
	Provider agent.Provider
	Name     string
	Prices   Prices
	Repeats  int
	// Concurrency runs up to this many cases at once, for a provider that
	// serves requests in parallel (Suite.Concurrency). Zero or one runs them
	// one at a time. Only cases that share no state should set it.
	Concurrency int
	// Live is true for a model built from a connection, whose answers can
	// vary between runs, and false for a scripted stand-in.
	Live bool
	// Journal, when set, keeps each finished case, so a stopped run resumes
	// where it stopped (#444). A caller keeps its runs under Label, so two
	// connections on one model don't share them.
	Journal Journal
	// Detail names the exact model and effort the connection pins, such as
	// "gemini-3.5-flash-lite, effort medium". A table header prints it, so
	// two runs on one connection name that points at different models look
	// different. Empty for a scripted model.
	Detail string
	// Escalations are the models a step may hand a case to, cheapest first.
	// Each one's usage counts under its own Name, at its own Prices, so two
	// entries that share a model id and differ in effort never merge.
	Escalations []Model
}

// Label is how a table header names m: its Name, its Detail, then each
// escalation the same way.
func (m Model) Label() string {
	label := m.Name
	if m.Detail != "" {
		label += " (" + m.Detail + ")"
	}
	for _, e := range m.Escalations {
		label += ", then " + e.Label()
	}
	return label
}
