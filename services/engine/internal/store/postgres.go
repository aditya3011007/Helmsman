// Package store is the engine's Postgres access layer for the run lifecycle:
// loading workflow versions, creating run + node_run rows, and writing
// per-node + per-run status transitions. It mirrors the gateway's ADR-005
// choice (database/sql + hand-written SQL, no ORM) — see ADR-012 for the
// Go-side reasoning.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"time"

	// pgx's stdlib shim registers itself with database/sql under the "pgx" name.
	_ "github.com/jackc/pgx/v5/stdlib"
)

// EnvDatabaseURL is the env variable the engine reads at startup. Must be
// a libpq-style URL: postgresql://user:pass@host:port/dbname.
const EnvDatabaseURL = "DATABASE_URL"

// Store is the engine's narrow Postgres access surface. Constructed once
// at startup, threaded through into the runner. Safe for concurrent use
// — the underlying *sql.DB pools connections.
type Store struct {
	db *sql.DB
}

// Open dials Postgres using the supplied DSN, validates the connection
// with a 5-second PING, configures pool defaults, and returns a *Store.
// Callers MUST call Close on shutdown.
func Open(ctx context.Context, dsn string) (*Store, error) {
	if dsn == "" {
		return nil, fmt.Errorf("store: empty DSN — set %s", EnvDatabaseURL)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	// Engine + worker fleet are modest; cap to keep Postgres connection
	// pressure predictable.
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(5 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}
	return &Store{db: db}, nil
}

// OpenFromEnv resolves DATABASE_URL from the environment then defers to Open.
// Returns the same "empty DSN" error if the env variable is missing.
func OpenFromEnv(ctx context.Context) (*Store, error) {
	return Open(ctx, os.Getenv(EnvDatabaseURL))
}

// Close releases the pool. Safe to call on a nil receiver.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DB returns the underlying pool for callers (tests) that need direct
// access. Production code should add a Store method rather than reaching
// through here.
func (s *Store) DB() *sql.DB { return s.db }
