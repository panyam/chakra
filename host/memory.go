package host

import (
	"context"

	agent "github.com/panyam/chakra"

	"github.com/panyam/chakra/store"

	"github.com/panyam/chakra/memory"
)

// memorySourceID is the MultiSource id for the working-memory tools. It sits
// alongside the "host" meta-tools and the per-server ids.
const memorySourceID = "memory"

// WithMemoryStore supplies the backing store for working memory
// (Config.Memory). Without it, memory uses an in-memory store that dies with
// the process. Pass a durable one (store/redis, store/gorm) to survive
// restarts. Per-session isolation is a separate setting. Set
// MemoryConfig.SessionScoped to namespace the store by run id. Ignored when
// Config.Memory is nil.
func WithMemoryStore(st agent.MemoryStore) AppOption {
	return func(o *appOptions) { o.memoryStore = st }
}

// registerMemory builds the MemorySource over store (in-memory when nil)
// and adds it to multi so its remember/recall/forget tools reach the model.
// The source is held on the App for summary injection and the /memory
// command.
func (a *App) registerMemory(multi *agent.MultiSource, st agent.MemoryStore) error {
	if st == nil {
		st = store.NewInMemoryMemoryStore()
	}
	var opts []memory.SourceOption
	if a.cfg.Memory != nil && a.cfg.Memory.SessionScoped {
		// currentRunID is lock-free. The memory tools and the summary/recall
		// injection both call it during a turn, while turnMu is already held,
		// so RunID would deadlock here.
		opts = append(opts, memory.WithNamespaceFunc(a.session.currentRunID))
		if a.session.store == nil {
			a.log.Warn("host: memory sessionScoped is set but no RunStore is configured; every session shares the default scratchpad (add WithRunStore / --session-store to isolate)")
		}
	}
	src, err := memory.NewSource(st, opts...)
	if err != nil {
		return err
	}
	if err := multi.Add(memorySourceID, src); err != nil {
		return err
	}
	a.memory = src
	return nil
}

// memoryStages returns memory's transient context producers. The first is the
// ambient scratchpad summary, and the second is the recall relevant to this
// turn. Both are woven in just before the user message. Recall goes closest,
// because it was retrieved for these exact words while the summary is
// ambient.
//
// Neither is written into history. See contextPipeline on why that split is
// structural. If a producer's store errors, the producer contributes nothing
// and the turn goes on.
func (a *App) memoryStages() []ContextStage {
	if a.memory == nil || a.cfg.Memory == nil {
		return nil
	}
	var out []ContextStage
	if a.cfg.Memory.InjectSummary {
		out = append(out, ContextStage{Name: "memory.summary", Run: func(ctx context.Context, msgs []agent.Message) []agent.Message {
			if len(msgs) == 0 {
				return msgs
			}
			s, err := a.memory.Summary(ctx, a.cfg.Memory.summaryOptions())
			if err != nil || s == "" {
				return msgs
			}
			return weaveBeforeUser(msgs, []string{s})
		}})
	}
	if a.cfg.Memory.InjectRecall {
		out = append(out, ContextStage{Name: "memory.recall", Run: func(ctx context.Context, msgs []agent.Message) []agent.Message {
			if len(msgs) == 0 {
				return msgs
			}
			r, err := a.memory.RecallRelevant(ctx, msgs[len(msgs)-1].Text, a.cfg.Memory.recallOptions())
			if err != nil || r == "" {
				return msgs
			}
			return weaveBeforeUser(msgs, []string{r})
		}})
	}
	return out
}
