// Sprint 6 / S06-05: the action.delay executor.
//
// Implements waits without blocking a worker goroutine: returns a
// *Reschedule on first call so the worker processor stamps the
// node_run row as `delayed` and re-enqueues via the delayed-enqueue
// ZSET (ADR-018). On re-delivery, the node_run.started_at is already
// set; the executor reads it from the NodeView and decides whether
// enough wall-clock has elapsed to return success.
//
// The `delayMs` config bound is 1..86_400_000 — anywhere from 1ms to
// 24h. The shared-types zod schema enforces these bounds at gateway
// validation time; this executor re-validates defensively in case
// the engine receives a workflow version that was inserted by a
// pre-validation path (seed scripts, integration tests).
package exec

import (
	"context"
	"fmt"
	"time"
)

// ActionDelay is the executor for `action.delay`. Stateless — all
// the timing state lives in the node_run row.
type ActionDelay struct {
	// now is an injectable clock so tests can verify the "elapsed >=
	// delay" branch without sleeping. Production code leaves this nil
	// and the executor falls back to time.Now.
	now func() time.Time
}

// NewActionDelay returns a stateless action.delay executor using the
// real clock.
func NewActionDelay() *ActionDelay { return &ActionDelay{} }

// NewActionDelayWithClock returns an action.delay executor backed by
// the supplied clock — used by tests that need deterministic timing
// without sleeping.
func NewActionDelayWithClock(now func() time.Time) *ActionDelay {
	return &ActionDelay{now: now}
}

// Execute returns ({}, *Reschedule) until the configured delay has
// elapsed since the node_run's started_at; thereafter returns
// ({}, nil) which the processor treats as success.
func (a *ActionDelay) Execute(_ context.Context, node NodeView, _ Inputs) (Output, error) {
	delayMs, err := readDelayMs(node)
	if err != nil {
		return nil, err
	}
	wantDelay := time.Duration(delayMs) * time.Millisecond

	clock := a.now
	if clock == nil {
		clock = time.Now
	}

	if node.StartedAt == nil {
		// First delivery — no started_at yet; the processor will stamp
		// one when it persists the `delayed` row, so for our purposes
		// the full delay remains.
		return Output{}, &Reschedule{Delay: wantDelay}
	}

	elapsed := clock().Sub(*node.StartedAt)
	if elapsed >= wantDelay {
		return Output{}, nil
	}

	// Still waiting — yield with the remaining delay so the scheduler
	// fires us at exactly the right wall-clock moment, not on a fixed
	// poll interval.
	return Output{}, &Reschedule{Delay: wantDelay - elapsed}
}

// readDelayMs pulls config.delayMs and validates its bounds.
func readDelayMs(node NodeView) (int64, error) {
	raw, ok := node.Config["delayMs"]
	if !ok {
		return 0, Permanentf(ClassConfig, "action.delay node %q: missing required config field 'delayMs'", node.ID)
	}
	var ms int64
	switch v := raw.(type) {
	case float64:
		ms = int64(v)
	case int:
		ms = int64(v)
	case int64:
		ms = v
	default:
		return 0, Permanentf(ClassConfig, "action.delay node %q: 'delayMs' must be a number, got %T", node.ID, raw)
	}
	const maxDelayMs = 24 * 60 * 60 * 1000
	if ms < 1 {
		return 0, Permanentf(ClassConfig, "action.delay node %q: 'delayMs' must be ≥ 1 (got %d)", node.ID, ms)
	}
	if ms > maxDelayMs {
		return 0, Permanentf(ClassConfig, "action.delay node %q: 'delayMs' exceeds %d (got %d)", node.ID, maxDelayMs, ms)
	}
	// fmt is referenced via Permanentf chain; explicit import keeps
	// linter happy in the rare case Permanentf's signature changes.
	_ = fmt.Sprintf
	return ms, nil
}
