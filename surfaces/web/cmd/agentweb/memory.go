package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/panyam/chakra/host"
	agentsurfaces "github.com/panyam/chakra/surfaces"
)

// memoryOptions are the --memory flags. They match agentchat's, except that
// agentweb always keeps each session's notes apart, because its sessions can
// belong to different people.
type memoryOptions struct {
	on     bool
	config host.MemoryConfig
	embed  agentsurfaces.EmbedSpec
}

func (m *memoryOptions) addFlags(fs *flag.FlagSet) {
	fs.BoolVar(&m.on, "memory", false, "enable working memory: remember/recall/forget tools the model manages across turns. Each session has its own notes")
	fs.BoolVar(&m.config.InjectSummary, "memory-inject-summary", false, "with --memory, prepend a summary of the notes before each turn (costs tokens; off = recall on demand)")
	fs.IntVar(&m.config.SummaryMaxItems, "memory-summary-max-items", 0, "with --memory-inject-summary, cap the summary to the newest N notes (0 = all)")
	fs.IntVar(&m.config.SummaryMaxChars, "memory-summary-max-chars", 0, "with --memory-inject-summary, cap the summary's length in characters (0 = no cap)")
	fs.BoolVar(&m.config.InjectRecall, "memory-inject-recall", false, "with --memory, inject notes relevant to each user message before the turn (best with --memory-embed-model)")
	fs.IntVar(&m.config.RecallTopK, "memory-recall-top-k", 0, "with --memory-inject-recall, max relevant notes to inject (0 = default 5)")
	fs.Float64Var(&m.config.RecallMinScore, "memory-recall-min-score", 0, "with --memory-inject-recall, drop notes below this relevance score (0 = no floor)")
	fs.StringVar(&m.embed.Model, "memory-embed-model", "", "with --memory, use semantic recall: embedding model for the notes (empty = the config's embedder, else substring match)")
	fs.StringVar(&m.embed.BaseURL, "memory-embed-url", "http://localhost:1234/v1", "OpenAI-compatible /embeddings endpoint for --memory-embed-model")
	fs.StringVar(&m.embed.APIKeyEnv, "memory-embed-api-key-env", "", "env var holding the embeddings API key")
	fs.IntVar(&m.embed.Dim, "memory-embed-dim", 1536, "with --memory-embed-model on a postgres --session-store, the pgvector column width (must match the embedding model)")
}

// spec is the memory every session gets, or nil without --memory. With a
// postgres session store the sessions share one connection, opened here,
// and their run ids keep the notes apart. Otherwise each App has a store of
// its own in memory.
func (m memoryOptions) spec(o appOptions, sessionStore string, byok bool) (*agentsurfaces.MemorySpec, error) {
	if !m.on {
		return nil, nil
	}
	if byok && m.embed.Model != "" {
		return nil, errors.New("--memory-embed-model would spend this server's key on visitors' notes, so it can't be used with --byok")
	}
	s := &agentsurfaces.MemorySpec{MemoryConfig: m.config, Embed: m.embed, SessionStore: sessionStore}
	s.SessionScoped = o.store != nil
	if byok || !strings.HasPrefix(sessionStore, "postgres") {
		return s, nil
	}
	cfg := &host.Config{}
	if o.configPath != "" {
		var err error
		if cfg, err = host.LoadConfig(o.configPath); err != nil {
			return nil, fmt.Errorf("load config: %w", err)
		}
	}
	var err error
	s.Store, err = agentsurfaces.MemoryStore(*s, cfg, nil)
	return s, err
}
