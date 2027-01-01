package host

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
)

// compactOff is the limit that means no compaction.
const compactOff = -1

// defaultKeepRecent is how many messages compaction keeps verbatim when the
// config doesn't say. It is the agent package's default.
const defaultKeepRecent = 6

// minChunkTokens keeps a very low limit from splitting one summary into many.
const minChunkTokens = 8000

// windowShare is how much of a model's window the conversation may fill, in
// percent. The estimate leaves out the tools' schemas, and it ran about 30%
// below the provider's own count on coding tasks (#699).
const windowShare = 70

// windowCap returns the highest limit that fits conn's window together with a
// reply, and 0 when the window is unknown.
func windowCap(name string, conn ConnectionConfig) (int, error) {
	if conn.ContextWindow == 0 {
		return 0, nil
	}
	reply := conn.MaxTokens
	if reply == 0 {
		reply = provider.DefaultLocalMaxTokens
	}
	n := conn.ContextWindow/100*windowShare - max(reply, 0)
	if n <= 0 {
		return 0, fmt.Errorf("host: connection %q: a contextWindow of %d leaves no room for a conversation beside a reply of %d tokens", name, conn.ContextWindow, reply)
	}
	return n, nil
}

// compactLimits holds how large a conversation may grow before compaction, for
// each connection. A session can change it while a turn runs.
type compactLimits struct {
	mu sync.Mutex
	// base is compaction.maxTokens, or compactOff without a compaction block.
	base int
	// byConn has the connections with their own limit. An App with one fixed
	// model uses the name "".
	byConn map[string]int
	// caps has the highest limit each connection's window allows. It doesn't
	// change after startup.
	caps map[string]int
}

func newCompactLimits(cfg *Config) (*compactLimits, error) {
	l := &compactLimits{base: compactOff, byConn: map[string]int{}, caps: map[string]int{}}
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
			most, err := windowCap(name, conn)
			if err != nil {
				return nil, err
			}
			if most > 0 {
				l.caps[name] = most
			}
		}
	}
	return l, nil
}

// of returns conn's limit, and compactOff for none. capped says that the
// model's window made it lower than the one that was set.
func (l *compactLimits) of(conn string) (limit int, capped bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, ok := l.byConn[conn]
	if !ok {
		n = l.base
	}
	if most, ok := l.caps[conn]; ok && n > most {
		return most, true
	}
	return max(n, compactOff), false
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
// is off. A connection with a ContextWindow never gets more than fits it. The
// count is an estimate from the text's length.
func (a *App) CompactAt() int {
	n, _ := a.compactAt()
	return n
}

func (a *App) compactAt() (limit int, capped bool) {
	_, active := a.Providers()
	return a.compactLimits.of(active)
}

// SetCompactAt changes that limit for the active connection, for this session.
// A negative number turns compaction off, and zero is an error. A number above
// what the connection's ContextWindow allows is kept, and CompactAt returns
// the lower one. The change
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
	was, _ := a.compactLimits.of(active)
	a.compactLimits.set(active, tokens)
	if save {
		a.persistOverlay("compaction limit", func(o *configOverlay) error {
			return o.setCompactAt(active, tokens)
		})
	}
	now, _ := a.compactLimits.of(active)
	return was != now, nil
}

// compactAtText says what the limit is now.
func (a *App) compactAtText() string {
	if a.team != nil {
		return "compaction: off, since a team's turns have none"
	}
	text := "compaction: off"
	n, capped := a.compactAt()
	if n > 0 {
		text = "compaction: at " + formatTokens(n) + " tokens"
	}
	if _, active := a.Providers(); active != "" {
		text += " for " + active
	}
	if capped {
		text += ", the most its contextWindow allows"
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
