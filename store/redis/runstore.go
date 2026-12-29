// Package redisstore is the durable Redis backend for agent.RunStore.
//
// It is a sibling module with its own go.mod, so the go-redis dependency
// is kept out of the root module. mcpkit splits its stores/ and
// stores/redis the same way. The wire format is encoding/json. Constraint
// A2 makes agent messages and events wire-serializable, so a Run
// round-trips Redis unchanged.
//
// Key layout, all under a configurable prefix (default
// DefaultKeyPrefix):
//
//	<prefix>:<runID>:meta      string — JSON {parentId, forkPoint, createdAt, labels}
//	<prefix>:<runID>:messages  list   — one JSON agent.Message per entry
//	<prefix>:<runID>:events    list   — one JSON agent.Event per entry
//	<prefix>:<runID>:updated   string — RFC 3339 time of the last append
//
// The meta key marks that the run exists. CreateRun claims it with SETNX,
// which detects a collision without losing data. Every other method
// checks the meta key before it touches the lists.
package redisstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/panyam/chakra"
)

// DefaultKeyPrefix namespaces every key this store writes. Other mcpkit
// primitives use the "mcpkit."-prefixed channel namespace. A deployment
// can share one Redis with them, and by default no keys collide.
const DefaultKeyPrefix = "mcpkit.agent.run"

// RunStore implements agent.RunStore on Redis. It is safe for concurrent
// use. Each method handles atomicity as follows.
//
//   - CreateRun is atomic (SETNX on the meta key).
//   - AppendMessages and AppendEvents check existence, then push without a
//     transaction. There is no delete API, so the gap between the two
//     steps cannot orphan data.
//   - ForkRun is atomic. The whole fork runs as one Lua script, and the
//     meta write is its last effect. So the fork is an exact cut of the
//     source, and a failed fork leaves no observable run (see ForkRun).
type RunStore struct {
	client *redis.Client
	prefix string
}

var (
	_ agent.RunStore   = (*RunStore)(nil)
	_ agent.RunDeleter = (*RunStore)(nil)
	_ agent.RunReader  = (*RunStore)(nil)
)

// Option customizes a RunStore.
type Option func(*RunStore)

// WithKeyPrefix overrides DefaultKeyPrefix.
func WithKeyPrefix(prefix string) Option {
	return func(s *RunStore) { s.prefix = prefix }
}

// New returns a RunStore over the given client. The client is shared,
// not owned: Close it wherever it was constructed.
func New(client *redis.Client, opts ...Option) *RunStore {
	s := &RunStore{client: client, prefix: DefaultKeyPrefix}
	for _, o := range opts {
		o(s)
	}
	return s
}

// runMeta is the JSON body of the meta key.
type runMeta struct {
	ParentID  string            `json:"parentId,omitempty"`
	ForkPoint int               `json:"forkPoint,omitempty"`
	CreatedAt time.Time         `json:"createdAt"`
	Labels    map[string]string `json:"labels,omitempty"`
}

func (s *RunStore) key(id, part string) string {
	return s.prefix + ":" + id + ":" + part
}

// newRunID generates a collision-resistant random ID for runs created
// without a caller-chosen name. 8 random bytes (16 hex chars) is plenty
// for a per-deployment run namespace; CreateRun still SETNX-guards it.
func newRunID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("redisstore: generating run ID: %w", err)
	}
	return "run-" + hex.EncodeToString(b[:]), nil
}

// claimMeta writes the meta key iff absent. Returns whether the claim
// won.
func (s *RunStore) claimMeta(ctx context.Context, id string, meta runMeta) (bool, error) {
	body, err := json.Marshal(meta)
	if err != nil {
		return false, fmt.Errorf("redisstore: encoding run meta: %w", err)
	}
	return s.client.SetNX(ctx, s.key(id, "meta"), body, 0).Result()
}

// CreateRun implements agent.RunStore.
func (s *RunStore) CreateRun(ctx context.Context, req agent.CreateRunRequest) (agent.CreateRunResponse, error) {
	meta := runMeta{CreatedAt: time.Now().UTC(), Labels: agent.MergeLabels(nil, req.Labels)}
	if req.RunID != "" {
		won, err := s.claimMeta(ctx, req.RunID, meta)
		if err != nil {
			return agent.CreateRunResponse{}, err
		}
		return agent.CreateRunResponse{RunID: req.RunID, Created: won}, nil
	}
	for {
		id, err := newRunID()
		if err != nil {
			return agent.CreateRunResponse{}, err
		}
		won, err := s.claimMeta(ctx, id, meta)
		if err != nil {
			return agent.CreateRunResponse{}, err
		}
		if won {
			return agent.CreateRunResponse{RunID: id, Created: true}, nil
		}
	}
}

// exists reports whether the run's meta key is present.
func (s *RunStore) exists(ctx context.Context, id string) (bool, error) {
	n, err := s.client.Exists(ctx, s.key(id, "meta")).Result()
	return n > 0, err
}

// appendJSON pushes one JSON-encoded entry per value onto the run's
// list, gated on the run existing.
func appendJSON[T any](ctx context.Context, s *RunStore, id, part string, values []T) (bool, error) {
	ok, err := s.exists(ctx, id)
	if err != nil || !ok {
		return false, err
	}
	if len(values) == 0 {
		return true, nil
	}
	encoded := make([]any, len(values))
	for i, v := range values {
		body, err := json.Marshal(v)
		if err != nil {
			return false, fmt.Errorf("redisstore: encoding %s entry: %w", part, err)
		}
		encoded[i] = body
	}
	if err := s.client.RPush(ctx, s.key(id, part), encoded...).Err(); err != nil {
		return false, err
	}
	return true, nil
}

// AppendMessages implements agent.RunStore. Before encoding, it stamps
// zero Timestamps per the agent.AppendMessagesRequest rule. So the stamp
// is part of the stored JSON body, and a fork copies it with no extra
// step.
func (s *RunStore) AppendMessages(ctx context.Context, req agent.AppendMessagesRequest) (agent.AppendMessagesResponse, error) {
	msgs := slices.Clone(req.Messages)
	now := time.Now().UTC()
	for i := range msgs {
		if msgs[i].Timestamp.IsZero() {
			msgs[i].Timestamp = now
		}
	}
	found, err := appendJSON(ctx, s, req.RunID, "messages", msgs)
	if err == nil && found && len(msgs) > 0 {
		err = s.client.Set(ctx, s.key(req.RunID, "updated"), now.Format(time.RFC3339Nano), 0).Err()
	}
	return agent.AppendMessagesResponse{Found: found}, err
}

// AppendEvents implements agent.RunStore.
func (s *RunStore) AppendEvents(ctx context.Context, req agent.AppendEventsRequest) (agent.AppendEventsResponse, error) {
	found, err := appendJSON(ctx, s, req.RunID, "events", req.Events)
	return agent.AppendEventsResponse{Found: found}, err
}

// loadList reads and decodes a run's whole list. A corrupt entry means
// someone wrote a non-JSON body. That is a storage-layer failure, so
// loadList returns an error instead of dropping the entry.
func loadList[T any](ctx context.Context, s *RunStore, id, part string) ([]T, error) {
	return loadRange[T](ctx, s, id, part, 0, -1)
}

// loadPage reads up to limit entries of one log after position after, by the
// agent.ListRunEventsRequest rules.
func loadPage[T any](ctx context.Context, s *RunStore, id, part string, after, limit int) (page []T, next int, more bool, err error) {
	after, limit = agent.RunPageBounds(after, limit)
	// LRANGE includes its end, so this asks for one entry past the page,
	// which says whether there are more.
	page, err = loadRange[T](ctx, s, id, part, after, after+limit)
	if err != nil {
		return nil, after, false, err
	}
	if len(page) > limit {
		page, more = page[:limit:limit], true
	}
	return page, after + len(page), more, nil
}

// loadRange decodes a log's entries from start to stop, both included. A
// stop of -1 is the last entry.
func loadRange[T any](ctx context.Context, s *RunStore, id, part string, start, stop int) ([]T, error) {
	raw, err := s.client.LRange(ctx, s.key(id, part), int64(start), int64(stop)).Result()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]T, len(raw))
	for i, body := range raw {
		if err := json.Unmarshal([]byte(body), &out[i]); err != nil {
			return nil, fmt.Errorf("redisstore: corrupt %s entry %d in run %q: %w", part, start+i, id, err)
		}
	}
	return out, nil
}

// LoadRun implements agent.RunStore. The returned Run is freshly
// decoded, so it never aliases store state.
func (s *RunStore) LoadRun(ctx context.Context, req agent.LoadRunRequest) (agent.LoadRunResponse, error) {
	body, err := s.client.Get(ctx, s.key(req.RunID, "meta")).Result()
	if errors.Is(err, redis.Nil) {
		return agent.LoadRunResponse{}, nil
	}
	if err != nil {
		return agent.LoadRunResponse{}, err
	}
	var meta runMeta
	if err := json.Unmarshal([]byte(body), &meta); err != nil {
		return agent.LoadRunResponse{}, fmt.Errorf("redisstore: corrupt meta for run %q: %w", req.RunID, err)
	}
	messages, err := loadList[agent.Message](ctx, s, req.RunID, "messages")
	if err != nil {
		return agent.LoadRunResponse{}, err
	}
	events, err := loadList[agent.Event](ctx, s, req.RunID, "events")
	if err != nil {
		return agent.LoadRunResponse{}, err
	}
	return agent.LoadRunResponse{
		Run: agent.Run{
			ID:        req.RunID,
			ParentID:  meta.ParentID,
			ForkPoint: meta.ForkPoint,
			CreatedAt: meta.CreatedAt,
			Labels:    meta.Labels,
			Messages:  messages,
			Events:    events,
		},
		Found: true,
	}, nil
}

// forkScript performs the whole fork as one atomic Lua execution. It
// checks the source, checks the target claim, cleans up stale garbage,
// copies both logs, and finally writes the meta key. That meta write
// commits the run into existence. Redis runs a script single-threaded,
// and the meta write is the script's last effect. So no partially-forked
// run is ever observable. The script DELs the target lists first. List
// entries can sit at an unclaimed target, left by a crashed
// pre-atomicity fork or by ad-hoc writes. The DEL means they never merge
// into the fork.
//
// KEYS: 1 srcMeta, 2 srcMessages, 3 srcEvents,
//
//	4 dstMeta, 5 dstMessages, 6 dstEvents
//
// ARGV: 1 dst meta JSON, 2 message-copy bound (copy the first n
// messages; 0 copies none), 3 copy-events flag ("1" copies the whole
// event log, and anything else skips it). A partial fork copies no
// events (see agent.ForkRunRequest). Returns 0 = source missing,
// 1 = target already claimed, 2 = committed.
const forkScript = `
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
if redis.call('EXISTS', KEYS[4]) == 1 then return 1 end
redis.call('DEL', KEYS[5], KEYS[6])
local n = tonumber(ARGV[2])
if n > 0 then
  local msgs = redis.call('LRANGE', KEYS[2], 0, n - 1)
  for i = 1, #msgs do redis.call('RPUSH', KEYS[5], msgs[i]) end
end
if ARGV[3] == '1' then
  local evts = redis.call('LRANGE', KEYS[3], 0, -1)
  for i = 1, #evts do redis.call('RPUSH', KEYS[6], evts[i]) end
end
local dst = cjson.decode(ARGV[1])
local src = cjson.decode(redis.call('GET', KEYS[1]))
if type(src.labels) == 'table' and next(src.labels) ~= nil then dst.labels = src.labels end
redis.call('SET', KEYS[4], cjson.encode(dst))
return 2
`

// Script outcomes, matching forkScript's return values.
const (
	forkSourceMissing = 0
	forkTargetClaimed = 1
	forkCommitted     = 2
)

// ListRuns implements agent.RunStore by scanning the meta keys. Redis
// SCAN gives no ordering guarantee, so the listing is not newest-first.
// The cursor is the raw SCAN cursor. A session picker that needs ordering
// sorts client-side or uses the gorm backend. MessageCount is an LLEN per
// run.
func (s *RunStore) ListRuns(ctx context.Context, req agent.ListRunsRequest) (agent.ListRunsResponse, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = agent.DefaultListRunsLimit
	}
	var cursor uint64
	if req.Cursor != "" {
		if c, err := strconv.ParseUint(req.Cursor, 10, 64); err == nil {
			cursor = c
		}
	}
	match := s.prefix + ":*:meta"
	keys, next, err := s.client.Scan(ctx, cursor, match, int64(limit)).Result()
	if err != nil {
		return agent.ListRunsResponse{}, err
	}
	infos := make([]agent.RunInfo, 0, len(keys))
	for _, key := range keys {
		id := strings.TrimSuffix(strings.TrimPrefix(key, s.prefix+":"), ":meta")
		body, err := s.client.Get(ctx, key).Result()
		if errors.Is(err, redis.Nil) {
			continue // evicted between scan and get
		}
		if err != nil {
			return agent.ListRunsResponse{}, err
		}
		var meta runMeta
		if err := json.Unmarshal([]byte(body), &meta); err != nil {
			return agent.ListRunsResponse{}, fmt.Errorf("redisstore: corrupt meta for run %q: %w", id, err)
		}
		info, err := s.runInfo(ctx, id, meta)
		if err != nil {
			return agent.ListRunsResponse{}, err
		}
		infos = append(infos, info)
	}
	var nextCursor string
	if next != 0 {
		nextCursor = strconv.FormatUint(next, 10)
	}
	return agent.ListRunsResponse{Runs: infos, NextCursor: nextCursor}, nil
}

// ForkRun implements agent.RunStore. The fork is all-or-nothing, because
// it runs as one Lua script (see forkScript). On error no run exists at
// the new ID, so NewRunID doubles as an idempotency key. Imagine a fork
// fails and the caller retries with the same deterministic ID. If the
// first attempt never committed, the retry starts clean. If it did
// commit, the retry gets Created=false for the existing, complete fork.
// LoadRun's ParentID confirms the lineage.
//
// The script is Redis's native atomicity primitive. The lock-free
// alternative copies the lists first, SETNXes the meta key last, and DELs
// stale lists on retry. We chose the script for the same reasons the gorm
// backend uses a transaction. Claiming last makes statement order a
// correctness invariant. It needs an extra cleanup step per retry. And it
// lets two concurrent forks of the same NewRunID interleave each other's
// half-written copies. The gorm transaction uses MVCC and doesn't block.
// A Redis script does briefly serialize the server, because Redis has
// only one atomicity primitive. Forks are infrequent and logs are
// session-sized, so the pause is negligible.
//
// The script touches both runs' keys, and a Redis Cluster may place them
// in different slots. We assume a session store runs against a single
// node or a replicated setup. A cluster deployment needs hash-tagged
// prefixes to co-locate the keys.
func (s *RunStore) ForkRun(ctx context.Context, req agent.ForkRunRequest) (agent.ForkRunResponse, error) {
	// We resolve the cut point against the source length observed here.
	// The script copies exactly the first n messages, so an append racing
	// the fork goes after the cut (agent.ForkRunRequest semantics).
	srcLen, err := s.client.LLen(ctx, s.key(req.RunID, "messages")).Result()
	if err != nil {
		return agent.ForkRunResponse{}, err
	}
	n := int(srcLen)
	if req.AtMessage > 0 && req.AtMessage < n {
		n = req.AtMessage
	}
	copyEvents := "0"
	if n == int(srcLen) {
		copyEvents = "1"
	}
	body, err := json.Marshal(runMeta{ParentID: req.RunID, ForkPoint: n, CreatedAt: time.Now().UTC()})
	if err != nil {
		return agent.ForkRunResponse{}, fmt.Errorf("redisstore: encoding run meta: %w", err)
	}

	fork := func(id string) (int64, error) {
		keys := []string{
			s.key(req.RunID, "meta"), s.key(req.RunID, "messages"), s.key(req.RunID, "events"),
			s.key(id, "meta"), s.key(id, "messages"), s.key(id, "events"),
		}
		return s.client.Eval(ctx, forkScript, keys, string(body), n, copyEvents).Int64()
	}

	id := req.NewRunID
	if id != "" {
		outcome, err := fork(id)
		if err != nil {
			return agent.ForkRunResponse{}, err
		}
		switch outcome {
		case forkSourceMissing:
			return agent.ForkRunResponse{}, nil
		case forkTargetClaimed:
			return agent.ForkRunResponse{RunID: id, Found: true, Created: false}, nil
		}
		return agent.ForkRunResponse{RunID: id, Found: true, Created: true, ForkPoint: n}, nil
	}
	for {
		if id, err = newRunID(); err != nil {
			return agent.ForkRunResponse{}, err
		}
		outcome, err := fork(id)
		if err != nil {
			return agent.ForkRunResponse{}, err
		}
		switch outcome {
		case forkSourceMissing:
			return agent.ForkRunResponse{}, nil
		case forkCommitted:
			return agent.ForkRunResponse{RunID: id, Found: true, Created: true, ForkPoint: n}, nil
		}
	}
}

// SetRunLabels implements agent.RunStore. It rewrites the meta key under
// WATCH, so a concurrent SetRunLabels or fork makes the transaction fail
// and it retries, and neither change is lost.
func (s *RunStore) SetRunLabels(ctx context.Context, req agent.SetRunLabelsRequest) (agent.SetRunLabelsResponse, error) {
	key := s.key(req.RunID, "meta")
	var found bool
	txf := func(tx *redis.Tx) error {
		body, err := tx.Get(ctx, key).Result()
		if errors.Is(err, redis.Nil) {
			found = false
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		var meta runMeta
		if err := json.Unmarshal([]byte(body), &meta); err != nil {
			return fmt.Errorf("redisstore: corrupt meta for run %q: %w", req.RunID, err)
		}
		meta.Labels = agent.MergeLabels(meta.Labels, req.Labels)
		out, err := json.Marshal(meta)
		if err != nil {
			return fmt.Errorf("redisstore: encoding run meta: %w", err)
		}
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.Set(ctx, key, out, 0)
			return nil
		})
		return err
	}
	for {
		err := s.client.Watch(ctx, txf, key)
		if errors.Is(err, redis.TxFailedErr) {
			continue
		}
		return agent.SetRunLabelsResponse{Found: found}, err
	}
}

// DeleteRun implements agent.RunDeleter. One MULTI removes the meta key,
// the two lists and the updated stamp, so a reader sees all of the run or
// none of it.
func (s *RunStore) DeleteRun(ctx context.Context, req agent.DeleteRunRequest) (agent.DeleteRunResponse, error) {
	var meta *redis.IntCmd
	_, err := s.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		meta = p.Del(ctx, s.key(req.RunID, "meta"))
		p.Del(ctx, s.key(req.RunID, "messages"), s.key(req.RunID, "events"), s.key(req.RunID, "updated"))
		return nil
	})
	if err != nil {
		return agent.DeleteRunResponse{}, err
	}
	return agent.DeleteRunResponse{Found: meta.Val() > 0}, nil
}

// runInfo builds a run's header from its meta, reading its message count and
// last append time.
func (s *RunStore) runInfo(ctx context.Context, id string, meta runMeta) (agent.RunInfo, error) {
	n, err := s.client.LLen(ctx, s.key(id, "messages")).Result()
	if err != nil {
		return agent.RunInfo{}, err
	}
	updated := meta.CreatedAt
	stamp, err := s.client.Get(ctx, s.key(id, "updated")).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return agent.RunInfo{}, err
	}
	if t, perr := time.Parse(time.RFC3339Nano, stamp); err == nil && perr == nil {
		updated = t
	}
	return agent.RunInfo{
		ID: id, ParentID: meta.ParentID, ForkPoint: meta.ForkPoint,
		CreatedAt: meta.CreatedAt, UpdatedAt: updated, MessageCount: int(n),
		Labels: meta.Labels,
	}, nil
}

// LoadRunInfo implements agent.RunReader.
func (s *RunStore) LoadRunInfo(ctx context.Context, req agent.LoadRunInfoRequest) (agent.LoadRunInfoResponse, error) {
	body, err := s.client.Get(ctx, s.key(req.RunID, "meta")).Result()
	if errors.Is(err, redis.Nil) {
		return agent.LoadRunInfoResponse{}, nil
	}
	if err != nil {
		return agent.LoadRunInfoResponse{}, err
	}
	var meta runMeta
	if err := json.Unmarshal([]byte(body), &meta); err != nil {
		return agent.LoadRunInfoResponse{}, fmt.Errorf("redisstore: corrupt meta for run %q: %w", req.RunID, err)
	}
	info, err := s.runInfo(ctx, req.RunID, meta)
	if err != nil {
		return agent.LoadRunInfoResponse{}, err
	}
	return agent.LoadRunInfoResponse{Info: info, Found: true}, nil
}

// ListRunEvents implements agent.RunReader.
func (s *RunStore) ListRunEvents(ctx context.Context, req agent.ListRunEventsRequest) (agent.ListRunEventsResponse, error) {
	if ok, err := s.exists(ctx, req.RunID); !ok {
		return agent.ListRunEventsResponse{}, err
	}
	page, next, more, err := loadPage[agent.Event](ctx, s, req.RunID, "events", req.After, req.Limit)
	if err != nil {
		return agent.ListRunEventsResponse{}, err
	}
	return agent.ListRunEventsResponse{Events: page, Next: next, More: more, Found: true}, nil
}

// ListRunMessages implements agent.RunReader.
func (s *RunStore) ListRunMessages(ctx context.Context, req agent.ListRunMessagesRequest) (agent.ListRunMessagesResponse, error) {
	if ok, err := s.exists(ctx, req.RunID); !ok {
		return agent.ListRunMessagesResponse{}, err
	}
	page, next, more, err := loadPage[agent.Message](ctx, s, req.RunID, "messages", req.After, req.Limit)
	if err != nil {
		return agent.ListRunMessagesResponse{}, err
	}
	return agent.ListRunMessagesResponse{Messages: page, Next: next, More: more, Found: true}, nil
}
