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

	"github.com/XSAM/otelsql"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/helmsman/helmsman/internal/events"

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
	// events, when non-nil, receives a NodeEvent / RunEvent after every
	// node_run / run status write (Sprint 10 / ADR-028). Optional: nil
	// means "don't emit" (the engine `run` CLI and most unit tests). Set
	// once at startup via SetEventSink, before any concurrent use.
	events events.Sink
}

// Open dials Postgres using the supplied DSN, validates the connection
// with a 5-second PING, configures pool defaults, and returns a *Store.
// Callers MUST call Close on shutdown.
func Open(ctx context.Context, dsn string) (*Store, error) {
	if dsn == "" {
		return nil, fmt.Errorf("store: empty DSN — set %s", EnvDatabaseURL)
	}
	// otelsql wraps the pgx driver so each query becomes a span under the
	// caller's context (Sprint 11 / S11-05, ADR-031). When tracing is off the
	// global no-op tracer makes this free. Conn-lifecycle spans are omitted to
	// keep the trace tree focused on real SQL.
	db, err := otelsql.Open("pgx", dsn,
		otelsql.WithAttributes(semconv.DBSystemPostgreSQL),
		otelsql.WithSpanOptions(otelsql.SpanOptions{
			OmitConnResetSession: true,
			OmitConnPrepare:      true,
			OmitConnectorConnect: true,
			OmitRows:             true,
		}),
	)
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

// SetEventSink attaches an events.Sink so node/run status writes publish
// live-execution events (Sprint 10 / ADR-028). MUST be called during
// single-threaded startup, before the Store is shared across goroutines —
// the field is read without synchronisation on the hot path. A nil sink is
// a no-op (events are simply not emitted). Safe on a nil receiver.
func (s *Store) SetEventSink(sink events.Sink) {
	if s == nil {
		return
	}
	s.events = sink
}
