package host

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	agent "github.com/panyam/chakra"
)

// compactOff is the limit that means no compaction.
const compactOff = -1

// defaultKeepRecent is how many messages compaction keeps verbatim when the
// config doesn't say. It is the agent package's default.
const defaultKeepRecent = 6

// minChunkTokens keeps a very low limit from splitting one summary into many.
const minChunkTokens = 8000

// compactLimits holds how large a conversation may grow before compaction, for
// each connection. A session can change it while a turn runs.
type compactLimits struct {
	mu sync.Mutex
	// base is compaction.maxTokens, or compactOff without a compaction block.
	base int
	// byConn has the connections with their own limit. An App with one fixed
	// model uses the name "".
	byConn map[string]int
}

func newCompactLimits(cfg *Config) (*compactLimits, error) {
	l := &compactLimits{base: compactOff, byConn: map[string]int{}}
	if cfg.Compaction != nil {
		if cfg.Compaction.MaxTokens == 0 {
			return nil, fmt.Errorf("host: compaction.maxTokens is required (a negative one turns compaction off)")
		}
		l.base = cfg.Compaction.MaxTokens
	}
	if cfg.Connections != nil {
		for name, conn := range cfg.Connections.Connections {
			if conn.CompactAt != 0 {
				l.byConn[name] = conn.CompactAt
			}
		}
	}
	return l, nil
}

// of returns conn's limit, and compactOff for none.
func (l *compactLimits) of(conn string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, ok := l.byConn[conn]
	if !ok {
		n = l.base
	}
	return max(n, compactOff)
}

func (l *compactLimits) set(conn string, tokens int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.byConn[conn] = tokens
}

// liveCompactor is an agent.SummarizingCompactor that reads its limit on every
// call, so a change reaches the next model call of a running turn.
type liveCompactor struct {
	provider   agent.Provider
	keepRecent int
	limit      func() int
	// used is the limit the last Compact read. Fits judges by it, because
	// lowering the limit during a summary would otherwise end the turn.
	used atomic.Int64
	// tail is about how many tokens the messages kept verbatim had then.
	tail atomic.Int64
}

// Compact implements agent.Compactor.
func (c *liveCompactor) Compact(ctx context.Context, history []agent.Message) ([]agent.Message, error) {
	limit := c.limit()
	c.used.Store(int64(limit))
	c.tail.Store(int64(agent.CharTokenEstimator{}.Estimate(history[max(0, len(history)-c.keepRecent):])))
	if limit <= 0 {
		return history, nil
	}
	s, err := agent.NewSummarizingCompactor(agent.SummarizingConfig{
		Provider:   c.provider,
		MaxTokens:  limit,
		KeepRecent: c.keepRecent,
		// After a switch to a smaller model the conversation can be larger
		// than that model's window, and the new model writes the summary.
		ChunkTokens: max(limit, minChunkTokens),
	})
	if err != nil {
		return nil, err
	}
	return s.Compact(ctx, history)
}

// Fits reports whether msgs are within the limit the last Compact used. The
// Runner ends the turn when they aren't.
func (c *liveCompactor) Fits(msgs []agent.Message) bool {
	limit := int(c.used.Load())
	return limit <= 0 || agent.CharTokenEstimator{}.Estimate(msgs) <= limit
}

// CompactAt returns how many tokens the conversation may reach before older
// messages are summarized, on the active connection. It is -1 when compaction
// is off. The count is an estimate from the text's length.
func (a *App) CompactAt() int {
	_, active := a.Providers()
	return a.compactLimits.of(active)
}

// SetCompactAt changes that limit for the active connection, for this session.
// A negative number turns compaction off, and zero is an error. The change
// takes effect on the next model call, also in a turn that is already running.
// Every observer gets a HostSessionUpdated. It fails on an App with a team,
// whose turns have no compaction.
func (a *App) SetCompactAt(tokens int) error {
	changed, err := a.switchCompactAt(tokens, false)
	if err == nil && changed {
		a.announceUpdate(a.compactAtText(), DispatchOptions{})
	}
	return err
}

// switchCompactAt sets the active connection's limit, and reports whether it
// was another one before. save writes it to the config overlay too.
func (a *App) switchCompactAt(tokens int, save bool) (changed bool, err error) {
	if a.team != nil {
		return false, fmt.Errorf("host: a team's turns have no compaction")
	}
	if tokens == 0 {
		return false, fmt.Errorf("host: the compaction limit needs at least 1 token")
	}
	tokens = max(tokens, compactOff)
	a.switchMu.Lock()
	defer a.switchMu.Unlock()
	_, active := a.Providers()
	was := a.compactLimits.of(active)
	a.compactLimits.set(active, tokens)
	if save {
		a.persistOverlay("compaction limit", func(o *configOverlay) error {
			return o.setCompactAt(active, tokens)
		})
	}
	return was != tokens, nil
}

// compactAtText says what the limit is now.
func (a *App) compactAtText() string {
	if a.team != nil {
		return "compaction: off, since a team's turns have none"
	}
	text := "compaction: off"
	if n := a.CompactAt(); n > 0 {
		text = "compaction: at " + formatTokens(n) + " tokens"
	}
	if _, active := a.Providers(); active != "" {
		text += " for " + active
	}
	return text
}

// compactWarning warns about a limit that is too low for the messages
// compaction keeps.
func (a *App) compactWarning() string {
	n, tail := a.CompactAt(), int(a.compactor.tail.Load())
	if n <= 0 || tail <= n {
		return ""
	}
	return fmt.Sprintf("\nCompaction keeps the last %d messages, and they are about %s tokens. A turn over the limit even after compacting ends with an error.",
		a.compactor.keepRecent, formatTokens(tail))
}

// parseTokens reads 150000, 150k, 1m or off.
func parseTokens(s string) (int, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "off" {
		return compactOff, nil
	}
	digits, unit := s, 1
	if d, ok := strings.CutSuffix(s, "k"); ok {
		digits, unit = d, 1000
	} else if d, ok := strings.CutSuffix(s, "m"); ok {
		digits, unit = d, 1_000_000
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n <= 0 || n > 1_000_000_000/unit {
		return 0, fmt.Errorf("%q isn't a number of tokens: use one like 150k, or off", s)
	}
	return n * unit, nil
}

// formatTokens writes 150000 as 150k.
func formatTokens(n int) string {
	if n >= 1000 && n%1000 == 0 {
		return strconv.Itoa(n/1000) + "k"
	}
	return strconv.Itoa(n)
}
