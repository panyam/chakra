package gormstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/panyam/chakra"
)

// runRow is a run's identity and lineage; its presence is the run's
// existence marker.
type runRow struct {
	ID        string    `gorm:"primaryKey"`
	ParentID  string    `gorm:"index"`
	ForkPoint int       `gorm:"not null;default:0"`
	CreatedAt time.Time `gorm:"not null"`

	// UpdatedAt is the time of the last append. It is nullable so that
	// AutoMigrate can add it to a table that already holds runs, and those
	// runs report CreatedAt. GORM's own update stamping is off, so setting
	// labels doesn't move it.
	UpdatedAt sql.NullTime `gorm:"autoUpdateTime:false"`

	// Labels is the run's labels as a JSON object, "" when it has none.
	Labels string `gorm:"type:text;not null;default:''"`
}

// TableName pins the table independent of GORM pluralization; operators
// reading psql expect agent_runs.
func (runRow) TableName() string { return "agent_runs" }

// runMessageRow is one agent.Message, JSON-encoded. Seq is a global
// autoincrement. Per-run order is "ORDER BY seq", and concurrent appends
// to different runs never contend on a per-run counter. The index on
// (run_id, seq) lets loadPage find where a page starts without reading any
// body. A database made before #717 also keeps its index on run_id alone.
type runMessageRow struct {
	Seq   int64  `gorm:"primaryKey;autoIncrement;index:idx_agent_run_messages_run_seq,priority:2"`
	RunID string `gorm:"not null;index:idx_agent_run_messages_run_seq,priority:1"`
	Body  string `gorm:"type:jsonb;not null"`
}

func (runMessageRow) TableName() string { return "agent_run_messages" }

// runEventRow is one agent.Event, JSON-encoded (see runMessageRow).
type runEventRow struct {
	Seq   int64  `gorm:"primaryKey;autoIncrement;index:idx_agent_run_events_run_seq,priority:2"`
	RunID string `gorm:"not null;index:idx_agent_run_events_run_seq,priority:1"`
	Body  string `gorm:"type:jsonb;not null"`
}

func (runEventRow) TableName() string { return "agent_run_events" }

// RunStore implements agent.RunStore on a GORM-managed database. Safe
// for concurrent use; every multi-statement operation (append batches,
// fork) runs in a transaction, so forks are exact cuts and appends are
// all-or-nothing.
type RunStore struct {
	db *gorm.DB
}

var (
	_ agent.RunStore   = (*RunStore)(nil)
	_ agent.RunDeleter = (*RunStore)(nil)
	_ agent.RunReader  = (*RunStore)(nil)
)

// New returns a RunStore over db, running AutoMigrate for the three
// tables unless WithoutAutoMigrate is passed. The db handle is shared,
// not owned: close it wherever it was opened.
func New(db *gorm.DB, opts ...Option) (*RunStore, error) {
	cfg := &config{}
	for _, o := range opts {
		o(cfg)
	}
	if !cfg.skipAutoMigrate {
		if err := db.AutoMigrate(&runRow{}, &runMessageRow{}, &runEventRow{}); err != nil {
			return nil, fmt.Errorf("gormstore: automigrate: %w", err)
		}
	}
	return &RunStore{db: db}, nil
}

// newRunID generates a collision-resistant random ID for runs created
// without a caller-chosen name; the ON CONFLICT claim still guards it.
func newRunID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("gormstore: generating run ID: %w", err)
	}
	return "run-" + hex.EncodeToString(b[:]), nil
}

// claimRun inserts the run row iff absent (ON CONFLICT DO NOTHING) and
// reports whether the claim won.
func claimRun(tx *gorm.DB, row runRow) (bool, error) {
	res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// CreateRun implements agent.RunStore.
func (s *RunStore) CreateRun(ctx context.Context, req agent.CreateRunRequest) (agent.CreateRunResponse, error) {
	db := s.db.WithContext(ctx)
	labels, err := encodeLabels(agent.MergeLabels(nil, req.Labels))
	if err != nil {
		return agent.CreateRunResponse{}, err
	}
	newRow := func(id string) runRow {
		now := time.Now().UTC()
		return runRow{ID: id, CreatedAt: now, UpdatedAt: sql.NullTime{Time: now, Valid: true}, Labels: labels}
	}
	if req.RunID != "" {
		won, err := claimRun(db, newRow(req.RunID))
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
		won, err := claimRun(db, newRow(id))
		if err != nil {
			return agent.CreateRunResponse{}, err
		}
		if won {
			return agent.CreateRunResponse{RunID: id, Created: true}, nil
		}
	}
}

// runExists reports whether the run row is present.
func runExists(tx *gorm.DB, id string) (bool, error) {
	err := tx.Select("id").First(&runRow{}, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// appendRows JSON-encodes values into newRow-built rows and inserts
// them in order inside tx, gated on the run existing.
func appendRows[T any](tx *gorm.DB, runID string, values []T, insert func(tx *gorm.DB, runID string, bodies []string) error) (bool, error) {
	ok, err := runExists(tx, runID)
	if err != nil || !ok {
		return false, err
	}
	if len(values) == 0 {
		return true, nil
	}
	bodies := make([]string, len(values))
	for i, v := range values {
		b, err := json.Marshal(v)
		if err != nil {
			return false, fmt.Errorf("gormstore: encoding entry: %w", err)
		}
		bodies[i] = string(b)
	}
	return true, insert(tx, runID, bodies)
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
	var found bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		found, err = appendRows(tx, req.RunID, msgs, func(tx *gorm.DB, runID string, bodies []string) error {
			rows := make([]runMessageRow, len(bodies))
			for i, b := range bodies {
				rows[i] = runMessageRow{RunID: runID, Body: b}
			}
			if err := tx.Create(&rows).Error; err != nil {
				return err
			}
			return tx.Model(&runRow{}).Where("id = ?", runID).UpdateColumn("updated_at", sql.NullTime{Time: now, Valid: true}).Error
		})
		return err
	})
	return agent.AppendMessagesResponse{Found: found}, err
}

// AppendEvents implements agent.RunStore.
func (s *RunStore) AppendEvents(ctx context.Context, req agent.AppendEventsRequest) (agent.AppendEventsResponse, error) {
	var found bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		found, err = appendRows(tx, req.RunID, req.Events, func(tx *gorm.DB, runID string, bodies []string) error {
			rows := make([]runEventRow, len(bodies))
			for i, b := range bodies {
				rows[i] = runEventRow{RunID: runID, Body: b}
			}
			return tx.Create(&rows).Error
		})
		return err
	})
	return agent.AppendEventsResponse{Found: found}, err
}

// loadBodies reads a run's log table in seq order and decodes each row.
// A corrupt row is a storage-layer failure. Sessions resume from this
// log, so loadBodies returns an error instead of dropping the row.
func loadBodies[T any](tx *gorm.DB, table, runID string) ([]T, error) {
	return decodeBodies[T](tx.Table(table).Where("run_id = ?", runID).Order("seq"), table, runID)
}

// loadPage reads up to limit entries of one log after position after, by the
// agent.ListRunEventsRequest rules.
func loadPage[T any](tx *gorm.DB, table, runID string, after, limit int) (page []T, next int, more bool, err error) {
	after, limit = agent.RunPageBounds(after, limit)
	log := func() *gorm.DB { return tx.Table(table).Where("run_id = ?", runID).Order("seq") }
	q := log()
	if after > 0 {
		// Find the last entry before the page from the index, then read on
		// from it. Offset on the query for the bodies would make Postgres
		// read and sort the whole run to return its last page.
		var before []int64
		if err := log().Offset(after-1).Limit(1).Pluck("seq", &before).Error; err != nil {
			return nil, after, false, err
		}
		if len(before) == 0 {
			return nil, after, false, nil
		}
		q = q.Where("seq > ?", before[0])
	}
	// One entry past the page says whether there are more.
	page, err = decodeBodies[T](q.Limit(limit+1), table, runID)
	if err != nil {
		return nil, after, false, err
	}
	if len(page) > limit {
		page, more = page[:limit:limit], true
	}
	return page, after + len(page), more, nil
}

// decodeBodies runs a query over one log and decodes its rows.
func decodeBodies[T any](q *gorm.DB, table, runID string) ([]T, error) {
	var bodies []string
	if err := q.Pluck("body", &bodies).Error; err != nil {
		return nil, err
	}
	if len(bodies) == 0 {
		return nil, nil
	}
	out := make([]T, len(bodies))
	for i, b := range bodies {
		if err := json.Unmarshal([]byte(b), &out[i]); err != nil {
			return nil, fmt.Errorf("gormstore: corrupt %s row %d in run %q: %w", table, i, runID, err)
		}
	}
	return out, nil
}

// LoadRun implements agent.RunStore. The returned Run is freshly
// decoded, so it never aliases store state.
func (s *RunStore) LoadRun(ctx context.Context, req agent.LoadRunRequest) (agent.LoadRunResponse, error) {
	db := s.db.WithContext(ctx)
	var row runRow
	err := db.First(&row, "id = ?", req.RunID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return agent.LoadRunResponse{}, nil
	}
	if err != nil {
		return agent.LoadRunResponse{}, err
	}
	messages, err := loadBodies[agent.Message](db, "agent_run_messages", req.RunID)
	if err != nil {
		return agent.LoadRunResponse{}, err
	}
	events, err := loadBodies[agent.Event](db, "agent_run_events", req.RunID)
	if err != nil {
		return agent.LoadRunResponse{}, err
	}
	labels, err := decodeLabels(row.ID, row.Labels)
	if err != nil {
		return agent.LoadRunResponse{}, err
	}
	return agent.LoadRunResponse{
		Run: agent.Run{
			ID:        row.ID,
			ParentID:  row.ParentID,
			ForkPoint: row.ForkPoint,
			CreatedAt: row.CreatedAt,
			Labels:    labels,
			Messages:  messages,
			Events:    events,
		},
		Found: true,
	}, nil
}

// ListRuns implements agent.RunStore and lists runs newest-first. A
// correlated subquery computes each message count, so one query returns
// the whole page. The cursor is a decimal offset. A session picker lists a
// small set of runs, so keyset paging would be overkill.
func (s *RunStore) ListRuns(ctx context.Context, req agent.ListRunsRequest) (agent.ListRunsResponse, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = agent.DefaultListRunsLimit
	}
	offset := 0
	if req.Cursor != "" {
		if n, err := strconv.Atoi(req.Cursor); err == nil && n > 0 {
			offset = n
		}
	}

	type row struct {
		ID           string
		ParentID     string
		ForkPoint    int
		CreatedAt    time.Time
		UpdatedAt    sql.NullTime
		Labels       string
		MessageCount int
	}
	var rows []row
	// fetch limit+1 to know whether a next page exists
	err := s.db.WithContext(ctx).
		Table("agent_runs AS r").
		Select("r.id, r.parent_id, r.fork_point, r.created_at, r.updated_at, r.labels, " +
			"(SELECT COUNT(*) FROM agent_run_messages m WHERE m.run_id = r.id) AS message_count").
		Order("r.created_at DESC, r.id ASC").
		Limit(limit + 1).Offset(offset).
		Scan(&rows).Error
	if err != nil {
		return agent.ListRunsResponse{}, err
	}

	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = strconv.Itoa(offset + limit)
	}
	infos := make([]agent.RunInfo, len(rows))
	for i, r := range rows {
		labels, err := decodeLabels(r.ID, r.Labels)
		if err != nil {
			return agent.ListRunsResponse{}, err
		}
		updated := r.CreatedAt
		if r.UpdatedAt.Valid {
			updated = r.UpdatedAt.Time
		}
		infos[i] = agent.RunInfo{
			ID: r.ID, ParentID: r.ParentID, ForkPoint: r.ForkPoint,
			CreatedAt: r.CreatedAt, UpdatedAt: updated, MessageCount: r.MessageCount,
			Labels: labels,
		}
	}
	return agent.ListRunsResponse{Runs: infos, NextCursor: next}, nil
}

// ForkRun implements agent.RunStore. One transaction runs the whole fork.
// It checks the source, resolves the cut point, claims the new run and
// copies both logs. So the fork is an exact cut of the source at commit
// time. See agent.ForkRunRequest for the AtMessage and event-log
// semantics.
//
// The transaction gives crash atomicity, NOT locking. Nothing here takes
// row locks on the source. There is no FOR UPDATE, and the read side of
// INSERT ... SELECT takes only AccessShare. So appends to the source never
// wait on a fork. Races don't need the transaction either. A racing append
// gets a seq above every existing row, and the seq-ordered LIMIT copies a
// deterministic prefix, so the append ends up after the cut.
//
// The transaction gives the RunStore its all-or-nothing contract. Imagine
// the process crashes mid-fork. The transaction rolls back to nothing, so
// no claim row sits over a partial copy for a retry to trust. Now imagine
// two replicas retry the same NewRunID. One gets a complete fork, and the
// other gets a clean Created=false.
//
// The lock-free alternative copies first, claims last, and DELETEs stale
// rows on retry. It can handle the crash case, but it has three costs. It
// needs an extra statement. It makes statement ORDER a correctness
// invariant. And concurrent retries with the same ID can interleave each
// other's half-written copies. The transaction avoids all three at no
// extra cost. So we use the database's native atomicity primitive, as the
// Redis backend uses its own (the atomic Lua script).
func (s *RunStore) ForkRun(ctx context.Context, req agent.ForkRunRequest) (agent.ForkRunResponse, error) {
	var resp agent.ForkRunResponse
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var src runRow
		err := tx.Select("id", "labels").First(&src, "id = ?", req.RunID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		forkRow := func(id string, n int) runRow {
			now := time.Now().UTC()
			return runRow{ID: id, ParentID: req.RunID, ForkPoint: n, CreatedAt: now, UpdatedAt: sql.NullTime{Time: now, Valid: true}, Labels: src.Labels}
		}

		var srcLen int64
		if err := tx.Table("agent_run_messages").Where("run_id = ?", req.RunID).Count(&srcLen).Error; err != nil {
			return err
		}
		n := int(srcLen)
		if req.AtMessage > 0 && req.AtMessage < n {
			n = req.AtMessage
		}

		id := req.NewRunID
		if id != "" {
			won, err := claimRun(tx, forkRow(id, n))
			if err != nil {
				return err
			}
			if !won {
				resp = agent.ForkRunResponse{RunID: id, Found: true, Created: false}
				return nil
			}
		} else {
			for {
				if id, err = newRunID(); err != nil {
					return err
				}
				won, err := claimRun(tx, forkRow(id, n))
				if err != nil {
					return err
				}
				if won {
					break
				}
			}
		}

		if n > 0 {
			if err := tx.Exec(
				"INSERT INTO agent_run_messages (run_id, body) SELECT ?, body FROM agent_run_messages WHERE run_id = ? ORDER BY seq LIMIT ?",
				id, req.RunID, n,
			).Error; err != nil {
				return err
			}
		}
		if n == int(srcLen) {
			if err := tx.Exec(
				"INSERT INTO agent_run_events (run_id, body) SELECT ?, body FROM agent_run_events WHERE run_id = ? ORDER BY seq",
				id, req.RunID,
			).Error; err != nil {
				return err
			}
		}
		resp = agent.ForkRunResponse{RunID: id, Found: true, Created: true, ForkPoint: n}
		return nil
	})
	return resp, err
}

// SetRunLabels implements agent.RunStore. It reads, merges and writes the
// labels in one transaction. On Postgres the read takes a row lock, so two
// concurrent calls can't drop each other's keys. SQLite serializes writers
// on its own.
func (s *RunStore) SetRunLabels(ctx context.Context, req agent.SetRunLabelsRequest) (agent.SetRunLabelsResponse, error) {
	var found bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Select("id", "labels")
		if tx.Dialector.Name() == "postgres" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row runRow
		err := q.First(&row, "id = ?", req.RunID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		labels, err := decodeLabels(row.ID, row.Labels)
		if err != nil {
			return err
		}
		body, err := encodeLabels(agent.MergeLabels(labels, req.Labels))
		if err != nil {
			return err
		}
		return tx.Model(&runRow{}).Where("id = ?", req.RunID).UpdateColumn("labels", body).Error
	})
	return agent.SetRunLabelsResponse{Found: found}, err
}

// encodeLabels stores no labels as "", so an unlabelled run's column stays
// at its default.
func encodeLabels(labels map[string]string) (string, error) {
	if len(labels) == 0 {
		return "", nil
	}
	b, err := json.Marshal(labels)
	if err != nil {
		return "", fmt.Errorf("gormstore: encoding labels: %w", err)
	}
	return string(b), nil
}

func decodeLabels(runID, body string) (map[string]string, error) {
	if body == "" {
		return nil, nil
	}
	var labels map[string]string
	if err := json.Unmarshal([]byte(body), &labels); err != nil {
		return nil, fmt.Errorf("gormstore: corrupt labels in run %q: %w", runID, err)
	}
	return labels, nil
}

// DeleteRun implements agent.RunDeleter. It removes the run row, its
// messages and its events in one transaction, so a reader sees all of the
// run or none of it.
func (s *RunStore) DeleteRun(ctx context.Context, req agent.DeleteRunRequest) (agent.DeleteRunResponse, error) {
	var found bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where("id = ?", req.RunID).Delete(&runRow{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		found = true
		if err := tx.Where("run_id = ?", req.RunID).Delete(&runMessageRow{}).Error; err != nil {
			return err
		}
		return tx.Where("run_id = ?", req.RunID).Delete(&runEventRow{}).Error
	})
	return agent.DeleteRunResponse{Found: found}, err
}

// LoadRunInfo implements agent.RunReader. It reads the run's row and counts
// its messages.
func (s *RunStore) LoadRunInfo(ctx context.Context, req agent.LoadRunInfoRequest) (agent.LoadRunInfoResponse, error) {
	db := s.db.WithContext(ctx)
	var row runRow
	err := db.First(&row, "id = ?", req.RunID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return agent.LoadRunInfoResponse{}, nil
	}
	if err != nil {
		return agent.LoadRunInfoResponse{}, err
	}
	var n int64
	if err := db.Table("agent_run_messages").Where("run_id = ?", req.RunID).Count(&n).Error; err != nil {
		return agent.LoadRunInfoResponse{}, err
	}
	labels, err := decodeLabels(row.ID, row.Labels)
	if err != nil {
		return agent.LoadRunInfoResponse{}, err
	}
	updated := row.CreatedAt
	if row.UpdatedAt.Valid {
		updated = row.UpdatedAt.Time
	}
	return agent.LoadRunInfoResponse{Found: true, Info: agent.RunInfo{
		ID: row.ID, ParentID: row.ParentID, ForkPoint: row.ForkPoint,
		CreatedAt: row.CreatedAt, UpdatedAt: updated, MessageCount: int(n), Labels: labels,
	}}, nil
}

// ListRunEvents implements agent.RunReader.
func (s *RunStore) ListRunEvents(ctx context.Context, req agent.ListRunEventsRequest) (agent.ListRunEventsResponse, error) {
	db := s.db.WithContext(ctx)
	if ok, err := runExists(db, req.RunID); !ok {
		return agent.ListRunEventsResponse{}, err
	}
	page, next, more, err := loadPage[agent.Event](db, "agent_run_events", req.RunID, req.After, req.Limit)
	if err != nil {
		return agent.ListRunEventsResponse{}, err
	}
	return agent.ListRunEventsResponse{Events: page, Next: next, More: more, Found: true}, nil
}

// ListRunMessages implements agent.RunReader.
func (s *RunStore) ListRunMessages(ctx context.Context, req agent.ListRunMessagesRequest) (agent.ListRunMessagesResponse, error) {
	db := s.db.WithContext(ctx)
	if ok, err := runExists(db, req.RunID); !ok {
		return agent.ListRunMessagesResponse{}, err
	}
	page, next, more, err := loadPage[agent.Message](db, "agent_run_messages", req.RunID, req.After, req.Limit)
	if err != nil {
		return agent.ListRunMessagesResponse{}, err
	}
	return agent.ListRunMessagesResponse{Messages: page, Next: next, More: more, Found: true}, nil
}
