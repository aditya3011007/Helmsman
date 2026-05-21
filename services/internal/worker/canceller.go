package worker

import (
	"context"
	"sync"

	"github.com/google/uuid"
)

// Canceller fans a "cancel run X" signal out to every in-flight
// execution for run X across this worker process. Sprint 6 / S06-06.
//
// Lifecycle:
//
//  1. Worker boot spawns SubscribeRunCancels (subscriber.go) — listens
//     on the redis channel ChannelRunCancel and calls CancelRun(runID)
//     for every message.
//
//  2. processor.Process calls WatchRun(parent, runID) just before
//     executor dispatch. WatchRun returns a context that is cancelled
//     when CancelRun fires for runID. The executor's ctx-aware code
//     (action.http's request, future ai.* nodes) tears down as a
//     result; control returns to processor.Process with a
//     context.Canceled error.
//
//  3. processor.Process recognises context.Canceled via the typed
//     error taxonomy (exec.Classify → ClassCancelled) and routes
//     into the cancellation path: marks the node_run as
//     `cancelled` and calls dispatcher.OnRunCancel which finalises
//     the run as `cancelled`.
//
// Concurrency: every method is safe under concurrent use. CancelRun
// can fire before any WatchRun (if a cancel arrives before the
// worker picks up a job for the run); WatchRun handles that by
// checking a "cancelled set" before returning the watcher context.
type Canceller struct {
	mu       sync.Mutex
	watchers map[uuid.UUID]map[*cancelHandle]struct{}
	cancelled map[uuid.UUID]struct{}
}

type cancelHandle struct {
	cancel context.CancelFunc
}

// NewCanceller constructs an empty Canceller.
func NewCanceller() *Canceller {
	return &Canceller{
		watchers:  make(map[uuid.UUID]map[*cancelHandle]struct{}),
		cancelled: make(map[uuid.UUID]struct{}),
	}
}

// WatchRun returns a context derived from parent that gets cancelled
// when CancelRun(runID) is invoked. The returned release func MUST be
// called when the caller no longer needs the watch (typically via
// defer) — frees the handle so it doesn't leak.
//
// If CancelRun(runID) was called BEFORE this WatchRun, the returned
// context is already cancelled (so the caller sees the signal on
// first read of ctx.Done()). This handles the race where a fast
// cancel arrives before the worker has picked up the run's first
// node job.
func (c *Canceller) WatchRun(parent context.Context, runID uuid.UUID) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	h := &cancelHandle{cancel: cancel}

	c.mu.Lock()
	if _, ok := c.cancelled[runID]; ok {
		// Already cancelled — fire immediately, no point indexing.
		c.mu.Unlock()
		cancel()
		return ctx, func() {}
	}
	set, ok := c.watchers[runID]
	if !ok {
		set = make(map[*cancelHandle]struct{}, 1)
		c.watchers[runID] = set
	}
	set[h] = struct{}{}
	c.mu.Unlock()

	release := func() {
		c.mu.Lock()
		if set := c.watchers[runID]; set != nil {
			delete(set, h)
			if len(set) == 0 {
				delete(c.watchers, runID)
			}
		}
		c.mu.Unlock()
		cancel()
	}
	return ctx, release
}

// CancelRun marks runID as cancelled and fires every WatchRun handle
// registered for it. Subsequent WatchRun calls for the same run
// return an already-cancelled context until ForgetRun is called or
// the worker restarts. Safe to call concurrently from the subscriber
// goroutine.
func (c *Canceller) CancelRun(runID uuid.UUID) {
	c.mu.Lock()
	c.cancelled[runID] = struct{}{}
	set := c.watchers[runID]
	delete(c.watchers, runID)
	c.mu.Unlock()
	for h := range set {
		h.cancel()
	}
}

// IsCancelled reports whether CancelRun(runID) has been called on
// this Canceller. The worker's terminal-status idempotency check
// uses this to short-circuit jobs that arrive AFTER a cancel —
// without it, a reclaimed PEL entry for a cancelled run could
// silently retry the work.
func (c *Canceller) IsCancelled(runID uuid.UUID) bool {
	c.mu.Lock()
	_, ok := c.cancelled[runID]
	c.mu.Unlock()
	return ok
}

// ForgetRun drops cancellation state for runID. Used at end-of-run
// finalisation so the set doesn't grow without bound. Idempotent.
func (c *Canceller) ForgetRun(runID uuid.UUID) {
	c.mu.Lock()
	delete(c.cancelled, runID)
	delete(c.watchers, runID)
	c.mu.Unlock()
}
