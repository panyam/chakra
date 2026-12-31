// Package surfaces holds wiring for the agent host surfaces. The terminal
// chat in surfaces/chat and the web bridge in surfaces/web both use it. Its
// construction helpers don't depend on any one surface, so each surface picks
// a backend from one spec string instead of re-deriving the mapping.
package surfaces

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/store"
	gormstore "github.com/panyam/chakra/store/gorm"
	redisstore "github.com/panyam/chakra/store/redis"
)

// RunStoreFromSpec maps a session-store spec to an agent.RunStore backend.
// It accepts these specs.
//
//   - "" (empty)            persistence off; returns (nil, nil) so the caller
//     leaves the host on its non-persisting default.
//   - "memory"              in-process resume/fork that dies with the process.
//   - "sqlite://path.db"    restart-surviving sessions on a local file, no
//     server required.
//   - "redis://host:port"   restart-surviving sessions in a running Redis.
//   - "postgres://user:pass@host:port/db"
//     (or "postgresql://…")  restart-surviving sessions in a running Postgres.
//
// An unknown spec is an error. The chat and web surfaces share the mapping,
// so one --session-store flag means the same thing in both.
func RunStoreFromSpec(spec string) (agent.RunStore, error) {
	switch {
	case spec == "":
		return nil, nil
	case spec == "memory":
		return store.NewInMemoryRunStore(), nil
	case strings.HasPrefix(spec, "redis://"):
		addr := strings.TrimPrefix(spec, "redis://")
		if addr == "" {
			return nil, fmt.Errorf("surfaces: --session-store redis:// needs host:port")
		}
		return redisstore.New(redis.NewClient(&redis.Options{Addr: addr})), nil
	case strings.HasPrefix(spec, "sqlite://"):
		path := strings.TrimPrefix(spec, "sqlite://")
		if path == "" {
			return nil, fmt.Errorf("surfaces: --session-store sqlite:// needs a file path")
		}
		return openGormStore(openSQLite(path))
	case isPostgres(spec):
		// gorm's postgres driver accepts the URL DSN verbatim.
		return openGormStore(postgres.Open(spec))
	default:
		return nil, fmt.Errorf("surfaces: unknown --session-store %q (want memory, sqlite://path.db, redis://host:port, or postgres://user:pass@host:port/db)", spec)
	}
}

// openSQLite opens path so that a writer waits for another one. The timeout
// alone isn't enough. A transaction that reads first and then writes gets
// "database is locked" at once if another wrote in between, and the store's
// appends do that. An immediate transaction takes the write lock at its start.
func openSQLite(path string) gorm.Dialector {
	return sqlite.Open(path + "?_busy_timeout=5000&_txlock=immediate")
}

// SessionStoreFromSpec is RunStoreFromSpec with the sessions' images and big
// tool results in blobs (store.WithBlobs), one folder per session:
//
//	<blobDir>/<session id>/blobs/
//
// An empty blobDir picks the place from spec.
//
//   - "sqlite://…/sessions.db" uses the folder beside it named like it,
//     …/sessions/.
//   - "memory" keeps the blobs in memory too.
//   - "redis://…" and "postgres://…" have no folder of their own, since
//     several machines can share them. Without a blobDir, images are stored
//     inline, and offloaded results are lost on a restart.
//
// An empty spec saves no sessions, so it returns (nil, nil) and ignores
// blobDir.
func SessionStoreFromSpec(spec, blobDir string) (agent.RunStore, error) {
	runs, err := RunStoreFromSpec(spec)
	if err != nil || runs == nil {
		return nil, err
	}
	if blobDir == "" {
		if spec == "memory" {
			return store.WithBlobs(runs, store.NewInMemoryBlobStore()), nil
		}
		db, ok := strings.CutPrefix(spec, "sqlite://")
		if !ok {
			return runs, nil
		}
		blobDir = blobDirFor(db)
	}
	blobs, err := store.NewFileBlobStore(blobDir)
	if err != nil {
		return nil, err
	}
	return store.WithBlobs(runs, blobs), nil
}

// blobDirFor names the folder beside a SQLite file. A file without an
// extension can't share its name with a folder.
func blobDirFor(db string) string {
	if ext := filepath.Ext(db); ext != "" && ext != filepath.Base(db) {
		return strings.TrimSuffix(db, ext)
	}
	return db + "-sessions"
}

// openGormStore opens the dialector and wraps it in the RunStore.
func openGormStore(dial gorm.Dialector) (agent.RunStore, error) {
	db, err := openGormDB(dial)
	if err != nil {
		return nil, err
	}
	return gormstore.New(db)
}

// openGormDB opens the dialector with SQL logging silenced. A surface's
// transcript is its output, and slow-query noise does not belong there.
func openGormDB(dial gorm.Dialector) (*gorm.DB, error) {
	db, err := gorm.Open(dial, &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		return nil, fmt.Errorf("surfaces: opening store: %w", err)
	}
	return db, nil
}
