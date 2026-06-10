package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/events"
)

// emitNode publishes a NodeEvent for a node_run status transition. No-op
// when no sink is attached (engine CLI / most unit tests). Best-effort —
// the sink swallows + logs its own errors so a redis blip never affects the
// DB write that already committed.
func (s *Store) emitNode(
	ctx context.Context,
	runID uuid.UUID,
	nodeID, nodeType, status string,
	attempt int,
	startedAt, finishedAt sql.NullTime,
	errMsg, errClass string,
) {
	if s.events == nil {
		return
	}
	s.events.PublishNode(ctx, events.NodeEvent{
		RunID:      runID.String(),
		NodeID:     nodeID,
		NodeType:   nodeType,
		Status:     status,
		Attempt:    attempt,
		StartedAt:  events.FormatTime(nullTimePtr(startedAt)),
		FinishedAt: events.FormatTime(nullTimePtr(finishedAt)),
		Error:      errMsg,
		ErrorClass: errClass,
	})
}

// emitRun publishes a RunEvent for a terminal run transition.
func (s *Store) emitRun(
	ctx context.Context,
	runID uuid.UUID,
	status string,
	startedAt, finishedAt sql.NullTime,
	errMsg string,
) {
	if s.events == nil {
		return
	}
	s.events.PublishRun(ctx, events.RunEvent{
		RunID:      runID.String(),
		Status:     status,
		StartedAt:  events.FormatTime(nullTimePtr(startedAt)),
		FinishedAt: events.FormatTime(nullTimePtr(finishedAt)),
		Error:      errMsg,
	})
}

// nullTimePtr converts a sql.NullTime into a *time.Time (nil when not valid).
func nullTimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}
