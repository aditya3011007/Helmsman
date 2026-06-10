package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ErrNotFound is returned by Load... methods when a row doesn't exist.
var ErrNotFound = errors.New("store: not found")

// LoadWorkflowVersion fetches a specific version, or the latest version
// when version == 0. Returns ErrNotFound when the workflow has no rows
// (or the requested version doesn't exist).
func (s *Store) LoadWorkflowVersion(ctx context.Context, workflowID uuid.UUID, version int) (*WorkflowVersion, error) {
	var (
		row     *sql.Row
		wv      WorkflowVersion
		dagJSON []byte
	)
	if version == 0 {
		row = s.db.QueryRowContext(ctx, `
			SELECT id, workflow_id, version, dag_json, created_at
			  FROM workflow_versions
			 WHERE workflow_id = $1
			 ORDER BY version DESC
			 LIMIT 1`, workflowID)
	} else {
		row = s.db.QueryRowContext(ctx, `
			SELECT id, workflow_id, version, dag_json, created_at
			  FROM workflow_versions
			 WHERE workflow_id = $1 AND version = $2`, workflowID, version)
	}
	err := row.Scan(&wv.ID, &wv.WorkflowID, &wv.Version, &dagJSON, &wv.CreatedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("store: load workflow version: %w", err)
	}
	wv.DagJSON = dagJSON
	return &wv, nil
}

// LoadWorkflowVersionByID fetches a specific version by its UUID. Used
// by the Sprint-7 engine `serve` dispatcher consumer which has the
// run's VersionID in hand and needs the corresponding DAG without
// re-deriving the version number.
//
// Returns ErrNotFound when the id isn't present.
func (s *Store) LoadWorkflowVersionByID(ctx context.Context, versionID uuid.UUID) (*WorkflowVersion, error) {
	var (
		wv      WorkflowVersion
		dagJSON []byte
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT id, workflow_id, version, dag_json, created_at
		  FROM workflow_versions
		 WHERE id = $1`, versionID).
		Scan(&wv.ID, &wv.WorkflowID, &wv.Version, &dagJSON, &wv.CreatedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("store: load workflow version by id: %w", err)
	}
	wv.DagJSON = dagJSON
	return &wv, nil
}

// CreateRun atomically inserts one runs row (status=running, started_at=now)
// + one node_runs row per Nodes entry (status=pending, attempt=1). Returns
// the created Run + the seeded NodeRuns in the same order as params.Nodes.
//
// All inserts share one transaction so a partial run skeleton can never
// reach the database.
func (s *Store) CreateRun(ctx context.Context, params CreateRunParams) (*Run, []*NodeRun, error) {
	if params.WorkflowID == uuid.Nil || params.VersionID == uuid.Nil {
		return nil, nil, fmt.Errorf("store: CreateRun: workflow_id and version_id are required")
	}
	if params.TriggerType == "" {
		params.TriggerType = TriggerManual
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("store: begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	run := &Run{
		WorkflowID:     params.WorkflowID,
		VersionID:      params.VersionID,
		Status:         RunRunning,
		TriggerType:    params.TriggerType,
		TriggerPayload: params.TriggerPayload,
	}
	// nullableJSON below coerces empty / nil bytes to a typed NULL so
	// the column is genuinely NULL when no trigger payload is supplied
	// (the trigger.manual CLI path), rather than the literal jsonb 'null'.
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO runs (workflow_id, version_id, status, trigger_type, started_at, trigger_payload)
		VALUES ($1, $2, $3, $4, now(), $5::jsonb)
		RETURNING id, started_at`,
		run.WorkflowID, run.VersionID, run.Status, run.TriggerType,
		nullableJSON(params.TriggerPayload),
	).Scan(&run.ID, &run.StartedAt); err != nil {
		return nil, nil, fmt.Errorf("store: insert run: %w", err)
	}

	nodeRuns := make([]*NodeRun, 0, len(params.Nodes))
	for _, n := range params.Nodes {
		nr := &NodeRun{
			RunID:    run.ID,
			NodeID:   n.ID,
			NodeType: n.Type,
			Status:   NodePending,
			Attempt:  1,
		}
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO node_runs (run_id, node_id, node_type, status, attempt)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id`,
			nr.RunID, nr.NodeID, nr.NodeType, nr.Status, nr.Attempt,
		).Scan(&nr.ID); err != nil {
			return nil, nil, fmt.Errorf("store: insert node_run %s: %w", n.ID, err)
		}
		nodeRuns = append(nodeRuns, nr)
	}

	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("store: commit: %w", err)
	}
	committed = true
	return run, nodeRuns, nil
}

// UpdateNodeRunParams carries the fields that may transition on a single
// node_run update. Zero / nil fields are NOT written: a transition to
// `running` typically sets status + started_at; a transition to a
// terminal status sets status + output/error + finished_at.
type UpdateNodeRunParams struct {
	Status     string
	InputJSON  []byte // pass through verbatim; nil → keep current value
	OutputJSON []byte
	Error      string

	// WorkerID is the queue.Consumer ID of the worker writing this
	// update (Sprint 5+). Empty string keeps the existing value via
	// COALESCE so in-process updates (RunInProcess in tests) don't
	// clobber a previously-recorded worker_id.
	WorkerID string

	// ErrorClass is the Sprint-6 typed-error class (ADR-017) — one of
	// network / http_5xx / timeout / unknown (transient) or
	// http_4xx / config / template / cancelled (permanent), or empty
	// on success / when no classifier ran. Empty preserves the
	// existing value via COALESCE so a transition that only updates
	// status doesn't accidentally clear the class.
	ErrorClass string

	// SetStartedAt and SetFinishedAt are explicit so callers control
	// timing without having to compute timestamps themselves.
	SetStartedAt  bool
	SetFinishedAt bool
}

// UpdateNodeRun applies the supplied transitions to one node_run row.
// Callers are expected to hold ordering invariants (don't move backwards
// from a terminal status).
func (s *Store) UpdateNodeRun(ctx context.Context, id uuid.UUID, p UpdateNodeRunParams) error {
	// COALESCE so nil-valued bytes preserve the existing value; status is
	// always overwritten because callers always know the desired status.
	var startedExpr, finishedExpr string
	if p.SetStartedAt {
		startedExpr = "now()"
	} else {
		startedExpr = "started_at"
	}
	if p.SetFinishedAt {
		finishedExpr = "now()"
	} else {
		finishedExpr = "finished_at"
	}
	// RETURNING the row's identity + timing so we can emit a live-execution
	// NodeEvent (ADR-028) without a second round-trip. A 0-row update
	// (unknown id) yields sql.ErrNoRows → ErrNotFound, preserving the prior
	// ExecContext+RowsAffected contract.
	q := fmt.Sprintf(`
		UPDATE node_runs
		   SET status      = $1,
		       input_json  = COALESCE($2::jsonb, input_json),
		       output_json = COALESCE($3::jsonb, output_json),
		       error       = NULLIF($4, ''),
		       worker_id   = COALESCE(NULLIF($5, ''), worker_id),
		       error_class = COALESCE(NULLIF($6, ''), error_class),
		       started_at  = %s,
		       finished_at = %s
		 WHERE id = $7
	 RETURNING run_id, node_id, node_type, status, attempt,
	           started_at, finished_at, COALESCE(error, ''), COALESCE(error_class, '')`,
		startedExpr, finishedExpr)

	var (
		runID      uuid.UUID
		nodeID     string
		nodeType   string
		status     string
		attempt    int
		startedAt  sql.NullTime
		finishedAt sql.NullTime
		errMsg     string
		errClass   string
	)
	err := s.db.QueryRowContext(ctx, q,
		p.Status, nullableJSON(p.InputJSON), nullableJSON(p.OutputJSON),
		p.Error, p.WorkerID, p.ErrorClass, id,
	).Scan(&runID, &nodeID, &nodeType, &status, &attempt,
		&startedAt, &finishedAt, &errMsg, &errClass)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: update node_run %s: %w", id, err)
	}

	s.emitNode(ctx, runID, nodeID, nodeType, status, attempt, startedAt, finishedAt, errMsg, errClass)
	return nil
}

// InsertRetryNodeRun inserts a new pending node_runs row for the next
// retry attempt. Called by the worker after a transient failure when
// attempt < MAX_ATTEMPTS. Returns the freshly-created row.
//
// The (run_id, node_id, attempt) unique constraint catches a race
// where two workers both try to schedule the same retry — the loser
// gets ErrNotFound (a sentinel for "another worker already created
// this") and can ack without duplicate effort.
func (s *Store) InsertRetryNodeRun(ctx context.Context, runID uuid.UUID, nodeID, nodeType string, attempt int) (*NodeRun, error) {
	nr := &NodeRun{
		RunID:    runID,
		NodeID:   nodeID,
		NodeType: nodeType,
		Status:   NodePending,
		Attempt:  attempt,
	}
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO node_runs (run_id, node_id, node_type, status, attempt)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (run_id, node_id, attempt) DO NOTHING
		RETURNING id`,
		runID, nodeID, nodeType, NodePending, attempt,
	).Scan(&nr.ID)
	if errors.Is(err, sql.ErrNoRows) {
		// Another worker won the race.
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: insert retry node_run (%s,%s,%d): %w", runID, nodeID, attempt, err)
	}
	return nr, nil
}

// FinishRun marks a run as completed (success/failed/cancelled). Sets
// finished_at to now and writes errMsg into runs.error when non-empty.
// Never reverts a row that is already in a terminal state — but enforces
// nothing at the SQL level; the runner is responsible for ordering.
func (s *Store) FinishRun(ctx context.Context, runID uuid.UUID, status, errMsg string) error {
	var (
		finalStatus string
		startedAt   sql.NullTime
		finishedAt  sql.NullTime
		finalErr    string
	)
	err := s.db.QueryRowContext(ctx, `
		UPDATE runs
		   SET status      = $1,
		       error       = NULLIF($2, ''),
		       finished_at = now()
		 WHERE id = $3
	 RETURNING status, started_at, finished_at, COALESCE(error, '')`,
		status, errMsg, runID,
	).Scan(&finalStatus, &startedAt, &finishedAt, &finalErr)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: finish run %s: %w", runID, err)
	}

	s.emitRun(ctx, runID, finalStatus, startedAt, finishedAt, finalErr)
	return nil
}

// LoadNodeRuns returns every node_run row for a run, ordered by NodeID.
// Used by tests + the future replay path (Sprint 10).
func (s *Store) LoadNodeRuns(ctx context.Context, runID uuid.UUID) ([]*NodeRun, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, run_id, node_id, node_type, status, input_json, output_json,
		       attempt, started_at, finished_at, COALESCE(error, ''),
		       COALESCE(worker_id, ''),
		       COALESCE(error_class, '')
		  FROM node_runs
		 WHERE run_id = $1
		 ORDER BY node_id`, runID)
	if err != nil {
		return nil, fmt.Errorf("store: load node_runs: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only rows close

	var out []*NodeRun
	for rows.Next() {
		nr := &NodeRun{}
		var input, output []byte
		if err := rows.Scan(
			&nr.ID, &nr.RunID, &nr.NodeID, &nr.NodeType, &nr.Status,
			&input, &output, &nr.Attempt, &nr.StartedAt, &nr.FinishedAt, &nr.Error, &nr.WorkerID,
			&nr.ErrorClass,
		); err != nil {
			return nil, fmt.Errorf("store: scan node_run: %w", err)
		}
		nr.InputJSON = input
		nr.OutputJSON = output
		out = append(out, nr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetNodeRun loads one node_run by its (run_id, node_id, attempt) tuple
// — the same unique key the worker job message carries. Returns
// ErrNotFound when no matching row exists.
func (s *Store) GetNodeRun(ctx context.Context, runID uuid.UUID, nodeID string, attempt int) (*NodeRun, error) {
	nr := &NodeRun{}
	var input, output []byte
	err := s.db.QueryRowContext(ctx, `
		SELECT id, run_id, node_id, node_type, status, input_json, output_json,
		       attempt, started_at, finished_at, COALESCE(error, ''),
		       COALESCE(worker_id, ''),
		       COALESCE(error_class, '')
		  FROM node_runs
		 WHERE run_id = $1 AND node_id = $2 AND attempt = $3`,
		runID, nodeID, attempt,
	).Scan(
		&nr.ID, &nr.RunID, &nr.NodeID, &nr.NodeType, &nr.Status,
		&input, &output, &nr.Attempt, &nr.StartedAt, &nr.FinishedAt, &nr.Error, &nr.WorkerID,
		&nr.ErrorClass,
	)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("store: get node_run (%s,%s,%d): %w", runID, nodeID, attempt, err)
	}
	nr.InputJSON = input
	nr.OutputJSON = output
	return nr, nil
}

// LoadRun returns a single run row.
func (s *Store) LoadRun(ctx context.Context, runID uuid.UUID) (*Run, error) {
	r := &Run{}
	var errStr sql.NullString
	// trigger_payload is jsonb (nullable). Scanned into []byte through
	// a sql.RawBytes-style temporary: nil bytes (SQL NULL) stay nil on
	// the struct so callers can distinguish "no payload" from "empty
	// object payload" cheaply.
	var payload []byte
	err := s.db.QueryRowContext(ctx, `
		SELECT id, workflow_id, version_id, status, trigger_type,
		       started_at, finished_at, COALESCE(error, ''), trigger_payload
		  FROM runs WHERE id = $1`, runID).Scan(
		&r.ID, &r.WorkflowID, &r.VersionID, &r.Status, &r.TriggerType,
		&r.StartedAt, &r.FinishedAt, &errStr, &payload,
	)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("store: load run: %w", err)
	}
	if errStr.Valid {
		r.Error = errStr.String
	}
	r.TriggerPayload = payload
	return r, nil
}

// nullableJSON returns sql.NullString-equivalent semantics for []byte:
// nil bytes become a typed NULL so the COALESCE in UpdateNodeRun
// preserves the existing column value. Non-nil zero-length bytes are
// treated as "no value to write" and also coerced to NULL — that's a
// deliberate ergonomic choice because empty-but-non-nil JSON makes no
// sense for input/output columns.
func nullableJSON(b []byte) interface{} {
	if len(b) == 0 {
		return nil
	}
	return b
}
