// Package jobs defines the message shape that the engine dispatcher
// enqueues onto Redis Streams and the worker consumes.
//
// One job represents a single (run_id, node_id, attempt) tuple — the
// smallest unit of work the worker can execute. The job intentionally
// carries no node config / no upstream output: the worker re-reads the
// workflow version + the parent node_runs from Postgres so the
// message stays small and the worker has access to fresh upstream
// outputs (which may have been written by a sibling worker after the
// dispatcher enqueued this job).
package jobs

import (
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
)

// SchemaVersion is the current message-format version. Bumped when the
// Job struct gains a required field. Unknown future versions are
// logged + DLQ'd by the worker, never crashed-on.
const SchemaVersion = 1

// Job is the wire format. Keep this struct small — every byte travels
// through Redis Streams + sits in pending lists during retries.
type Job struct {
	SchemaVersion int       `json:"v"`
	RunID         uuid.UUID `json:"run_id"`
	NodeID        string    `json:"node_id"`
	Attempt       int       `json:"attempt"`
	// TraceParent carries the W3C `traceparent` of the dispatcher's span so
	// the worker's node-execute span joins the same trace (Sprint 11 / S11-05,
	// ADR-031). OPTIONAL — empty when tracing is disabled or the dispatcher
	// had no active span; the worker simply starts a root span in that case,
	// so SchemaVersion stays 1 (no required-field change). The job otherwise
	// carries no context to keep the message small.
	TraceParent string `json:"tp,omitempty"`
}

// New returns a Job with the current SchemaVersion baked in.
func New(runID uuid.UUID, nodeID string, attempt int) Job {
	return Job{
		SchemaVersion: SchemaVersion,
		RunID:         runID,
		NodeID:        nodeID,
		Attempt:       attempt,
	}
}

// Marshal encodes the job as a single JSON-byte string suitable for
// stuffing into a Redis Stream field.
func (j Job) Marshal() ([]byte, error) {
	if j.RunID == uuid.Nil {
		return nil, fmt.Errorf("jobs.Marshal: run_id must be set")
	}
	if j.NodeID == "" {
		return nil, fmt.Errorf("jobs.Marshal: node_id must be set")
	}
	if j.Attempt < 1 {
		return nil, fmt.Errorf("jobs.Marshal: attempt must be ≥ 1 (got %d)", j.Attempt)
	}
	if j.SchemaVersion == 0 {
		j.SchemaVersion = SchemaVersion
	}
	return json.Marshal(j)
}

// Unmarshal decodes a job from its wire bytes. Returns ErrUnknownVersion
// when the message advertises a SchemaVersion newer than this binary
// supports — caller (worker) should ack + DLQ, never crash.
func Unmarshal(b []byte) (Job, error) {
	var j Job
	if err := json.Unmarshal(b, &j); err != nil {
		return Job{}, fmt.Errorf("jobs.Unmarshal: %w", err)
	}
	if j.SchemaVersion > SchemaVersion {
		return j, ErrUnknownVersion
	}
	if j.RunID == uuid.Nil || j.NodeID == "" || j.Attempt < 1 {
		return j, fmt.Errorf("jobs.Unmarshal: incomplete job %+v", j)
	}
	return j, nil
}

// ErrUnknownVersion is returned by Unmarshal when the wire message
// advertises a SchemaVersion this binary doesn't understand.
var ErrUnknownVersion = fmt.Errorf("jobs.Unmarshal: unknown schema version (worker is older than dispatcher?)")
