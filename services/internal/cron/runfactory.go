package cron

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/store"
)

// FactoryStore is the slice of *store.Store the StoreRunStarter
// needs. Narrower than the Scheduler's ScheduleStore so test fakes
// can mock just this surface.
type FactoryStore interface {
	LoadWorkflowVersion(ctx context.Context, workflowID uuid.UUID, version int) (*store.WorkflowVersion, error)
	CreateRun(ctx context.Context, params store.CreateRunParams) (*store.Run, []*store.NodeRun, error)
}

// StoreRunStarter implements RunStarter against the real *store.Store.
// One per Scheduler is fine — stateless.
type StoreRunStarter struct {
	store FactoryStore
}

// NewStoreRunStarter constructs a StoreRunStarter wrapping the
// supplied store.
func NewStoreRunStarter(s FactoryStore) *StoreRunStarter {
	return &StoreRunStarter{store: s}
}

// CreateScheduledRun materialises a run skeleton for a scheduled
// fire. Mirrors the gateway-side createRunSkeleton (Sprint 7 /
// S07-01 src/db/runs.ts) but lives engine-side because the cron
// scheduler is in-process with the engine.
//
// Steps:
//  1. Load the workflow's latest version (versions are immutable; a
//     schedule fires against whatever is current at fire time).
//  2. Parse + re-validate the stored DAG. A node-type-registry
//     change between save and fire could invalidate the DAG — fail
//     early rather than half-create the run.
//  3. Build trigger_payload = {scheduled_at, schedule_id, cron_expr}.
//  4. CreateRun with trigger_type='schedule' and the payload bytes.
//
// Returns the new run id on success. Errors are propagated for the
// Scheduler to log; the caller is expected to advance to the next
// slot regardless (a failed fire is logged + abandoned, NOT
// retried — retry-on-schedule-fire semantics would be footguns).
func (f *StoreRunStarter) CreateScheduledRun(
	ctx context.Context,
	sch *store.Schedule,
	scheduledAt time.Time,
) (uuid.UUID, error) {
	wv, err := f.store.LoadWorkflowVersion(ctx, sch.WorkflowID, 0)
	if err != nil {
		return uuid.Nil, fmt.Errorf("cron: load workflow version: %w", err)
	}
	d, err := dag.ParseAndValidate(wv.DagJSON)
	if err != nil {
		return uuid.Nil, fmt.Errorf("cron: dag validate (workflow %s v%d): %w",
			sch.WorkflowID, wv.Version, err)
	}

	payload := map[string]any{
		"scheduled_at": scheduledAt.UTC().Format(time.RFC3339Nano),
		"schedule_id":  sch.ID.String(),
		"cron_expr":    sch.CronExpr,
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return uuid.Nil, fmt.Errorf("cron: marshal trigger payload: %w", err)
	}

	nodeSpecs := make([]store.NodeSpec, len(d.Nodes))
	for i, n := range d.Nodes {
		nodeSpecs[i] = store.NodeSpec{ID: n.ID, Type: n.Type}
	}

	run, _, err := f.store.CreateRun(ctx, store.CreateRunParams{
		WorkflowID:     sch.WorkflowID,
		VersionID:      wv.ID,
		TriggerType:    store.TriggerSchedule,
		TriggerPayload: payloadBytes,
		Nodes:          nodeSpecs,
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("cron: create run: %w", err)
	}
	return run.ID, nil
}
