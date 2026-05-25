package store

import (
	"time"

	"github.com/google/uuid"
)

// Run statuses (mirror the CHECK constraint on `runs.status`). Stable
// strings — also referenced from the Sprint-10 live-view UI.
const (
	RunPending    = "pending"
	RunRunning    = "running"
	RunSuccess    = "success"
	RunFailed     = "failed"
	RunCancelled  = "cancelled"
	RunCancelling = "cancelling"
)

// NodeRun statuses (mirror the CHECK constraint on `node_runs.status`).
//
// `delayed` is Sprint 6 / S06-05: action.delay nodes (and any future
// executor that returns *exec.Reschedule) sit in this status between
// re-deliveries. The worker treats it as non-terminal — re-delivery
// resumes execution rather than acking as a no-op.
//
// `cancelled` is Sprint 6 / S06-06: any node that was running or
// pending when its parent run got cancelled lands here. Terminal.
const (
	NodePending   = "pending"
	NodeRunning   = "running"
	NodeSuccess   = "success"
	NodeFailed    = "failed"
	NodeSkipped   = "skipped"
	NodeDelayed   = "delayed"
	NodeCancelled = "cancelled"
)

// Trigger types (mirror `runs.trigger_type` CHECK constraint).
const (
	TriggerManual   = "manual"
	TriggerWebhook  = "webhook"
	TriggerSchedule = "schedule"
)

// WorkflowVersion is one immutable snapshot of a workflow's DAG.
type WorkflowVersion struct {
	ID         uuid.UUID
	WorkflowID uuid.UUID
	Version    int
	DagJSON    []byte // raw jsonb bytes; engine unmarshals via internal/dag
	CreatedAt  time.Time
}

// Run is one execution attempt of a workflow version.
type Run struct {
	ID          uuid.UUID
	WorkflowID  uuid.UUID
	VersionID   uuid.UUID
	Status      string // RunPending/...
	TriggerType string // TriggerManual/...
	StartedAt   *time.Time
	FinishedAt  *time.Time
	Error       string // empty when no error
	// TriggerPayload is the inbound trigger data carried on the run.
	// Sprint 7: gateway POST /hooks/:token stamps {body, headers, query};
	// Sprint 7 / S07-03 cron stamps {scheduled_at, schedule_id,
	// cron_expr}; CLI `engine run --input ...` leaves it nil (the
	// trigger.manual executor falls back to its constructor binding).
	//
	// Stored as raw jsonb bytes (or nil for SQL NULL). The worker
	// processor json.Unmarshals once per job into the typed slot on
	// exec.NodeView.TriggerPayload — trigger.* executors consume the
	// decoded value, not the bytes.
	TriggerPayload []byte
}

// NodeRun is one (run, node, attempt) tuple. The (run_id, node_id, attempt)
// triple is unique in Postgres (01-schema.sql), backing Sprint-5's
// exactly-once-per-attempt guarantee.
type NodeRun struct {
	ID         uuid.UUID
	RunID      uuid.UUID
	NodeID     string
	NodeType   string
	Status     string
	InputJSON  []byte // nil → SQL NULL
	OutputJSON []byte
	Attempt    int
	StartedAt  *time.Time
	FinishedAt *time.Time
	Error      string
	// WorkerID is the queue.Consumer ID of the worker that processed
	// this attempt (Sprint 5+, S05-06). Empty when the row was driven
	// by the in-process runner (tests, or the Sprint-4 RunInProcess
	// path) or hasn't been claimed yet.
	WorkerID string
	// ErrorClass is the Sprint-6 typed-error class (ADR-017) — one
	// of the exec.Class* constants (network / http_5xx / timeout /
	// unknown / http_4xx / config / template / cancelled), or empty
	// when the row succeeded.
	ErrorClass string
}

// CreateRunParams is the input to Store.CreateRun. Nodes is the
// already-validated *dag.Dag node slice rendered down to (id, type) tuples
// so internal/store doesn't import internal/dag (one-way dependency).
//
// TriggerPayload (Sprint 7) is optional raw jsonb bytes; nil → SQL NULL.
type CreateRunParams struct {
	WorkflowID     uuid.UUID
	VersionID      uuid.UUID
	TriggerType    string
	TriggerPayload []byte
	Nodes          []NodeSpec
}

// NodeSpec is the minimal description of a node required to seed a
// pending node_runs row.
type NodeSpec struct {
	ID   string
	Type string
}
