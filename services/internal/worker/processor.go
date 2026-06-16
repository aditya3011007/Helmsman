// Package worker contains the Processor that turns a queue.Delivery
// into a persisted node_run + dispatcher callback. The cmd/worker
// binary wires N Processors behind one queue.Consumer; each one
// processes a single delivery end-to-end (idempotency check → load DAG
// → resolve templates → execute → persist → on-success/on-failure →
// ack).
//
// Concurrency: Processors are designed to be invoked from multiple
// goroutines per worker process. Caches inside the Processor use
// sync.Mutex to stay race-free.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/helmsman/helmsman/internal/backoff"
	"github.com/helmsman/helmsman/internal/credentials"
	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/telemetry"
)

// ProcessorStore is the storage surface the Processor uses. *store.Store
// satisfies it; tests pass fakes.
type ProcessorStore interface {
	LoadRun(ctx context.Context, runID uuid.UUID) (*store.Run, error)
	LoadWorkflowVersion(ctx context.Context, workflowID uuid.UUID, version int) (*store.WorkflowVersion, error)
	LoadNodeRuns(ctx context.Context, runID uuid.UUID) ([]*store.NodeRun, error)
	GetNodeRun(ctx context.Context, runID uuid.UUID, nodeID string, attempt int) (*store.NodeRun, error)
	UpdateNodeRun(ctx context.Context, id uuid.UUID, p store.UpdateNodeRunParams) error
	FinishRun(ctx context.Context, runID uuid.UUID, status, errMsg string) error
	InsertRetryNodeRun(ctx context.Context, runID uuid.UUID, nodeID, nodeType string, attempt int) (*store.NodeRun, error)
	// GetCredentialForWorkflowOwner loads a credential scoped to the run's
	// workflow owner (Sprint 11 / S11-04). Returns store.ErrNotFound when the
	// credential doesn't exist or isn't owned by the workflow's user.
	GetCredentialForWorkflowOwner(ctx context.Context, workflowID, credentialID uuid.UUID) (*store.Credential, error)
}

// JoinHook is the dispatcher subset the processor calls after a node
// reaches a terminal status. *runner.Dispatcher satisfies it.
//
// OnRunCancel (Sprint 6 / S06-06) is invoked when a node terminates
// because the run was cancelled (not because it failed on its own).
// The dispatcher marks every other pending/running/delayed node_run
// for the run as `cancelled`, deletes the pending hash + delayed
// ZSET entries, and sets runs.status = `cancelled`.
type JoinHook interface {
	OnNodeSuccess(ctx context.Context, dg *dag.Dag, runID uuid.UUID, completedNodeID string) error
	OnNodeFailure(ctx context.Context, runID uuid.UUID, failedNodeID string, cause error) error
	OnRunCancel(ctx context.Context, runID uuid.UUID, cause error) error
}

// RetryProducer is what the processor needs to (a) re-enqueue a
// transient-failure job at attempt+1 (with optional backoff delay),
// and (b) write a permanent / max-attempts failure to the dead-letter
// stream. *queue.Producer satisfies it; tests pass a recorder fake.
//
// EnqueueAfter MUST treat delay <= 0 as immediate (same semantics as
// Enqueue) so the processor's retry branch is a clean one-call swap.
type RetryProducer interface {
	Enqueue(ctx context.Context, j jobs.Job) (string, error)
	EnqueueAfter(ctx context.Context, j jobs.Job, delay time.Duration) (string, error)
	EnqueueDLQ(ctx context.Context, raw []byte, reason string) (string, error)
}

// Processor turns a queue.Delivery into a persisted node_run.
//
// One Processor per worker goroutine; carries its own per-workflow
// DAG cache so a hot workflow parses only once per goroutine.
type Processor struct {
	store       ProcessorStore
	registry    *exec.Registry
	join        JoinHook
	producer    RetryProducer
	logger      *slog.Logger
	nodeTimeout time.Duration
	workerID    string
	maxAttempts int
	backoffCfg  backoff.Config
	canceller   *Canceller

	dagCache *dagCache
	now      func() time.Time
}

// Config tunes processor behavior. Zero values give safe defaults.
type Config struct {
	// NodeTimeout caps each executor invocation. Default 60s.
	NodeTimeout time.Duration
	// DagCacheSize caps the in-memory parsed-DAG cache. Default 32.
	DagCacheSize int
	// WorkerID stamps every UpdateNodeRun call so the node_runs row
	// records which worker (queue.Consumer ID) processed the attempt.
	// Empty = don't stamp (leaves the column as-is via COALESCE in SQL).
	WorkerID string
	// MaxAttempts caps how many times a transient failure can re-enqueue
	// the same (run_id, node_id) job before the worker DLQs and finalizes.
	// Default 3. May be overridden per-node via the node's config.retry
	// block at runtime (S06-02).
	MaxAttempts int
	// BackoffConfig controls the exponential-backoff curve applied to
	// retry re-enqueues (Sprint 6 / ADR-018). Zero-valued fields fall
	// back to backoff package defaults. Per-node config.retry can
	// override Base/MaxDelay/MaxAttempts at runtime.
	BackoffConfig backoff.Config
	// Canceller routes redis run-cancel signals (Sprint 6 / S06-06)
	// into the per-node execCtx so an in-flight HTTP request, etc.,
	// aborts cleanly. nil disables cancellation (only safe for tests
	// that don't exercise the cancel path).
	Canceller *Canceller
}

// New constructs a Processor.
//
// retryProducer may be nil when the processor is used purely in tests
// that don't exercise the retry/DLQ path (Sprint-5 in-memory unit
// tests can opt into a nil producer; the retry path falls back to
// going straight to the failure-final state).
func New(s ProcessorStore, r *exec.Registry, j JoinHook, retryProducer RetryProducer, logger *slog.Logger, cfg Config) *Processor {
	if cfg.NodeTimeout <= 0 {
		cfg.NodeTimeout = 60 * time.Second
	}
	if cfg.DagCacheSize <= 0 {
		cfg.DagCacheSize = 32
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 3
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Processor{
		store:       s,
		registry:    r,
		join:        j,
		producer:    retryProducer,
		logger:      logger,
		nodeTimeout: cfg.NodeTimeout,
		workerID:    cfg.WorkerID,
		maxAttempts: cfg.MaxAttempts,
		backoffCfg:  cfg.BackoffConfig,
		canceller:   cfg.Canceller,
		dagCache:    newDagCache(cfg.DagCacheSize),
		now:         time.Now,
	}
}

// Process processes one delivery end-to-end and acks it.
//
// Returns the per-node status that was persisted (for logging /
// metrics) and a non-nil error only for OPERATIONAL failures (Postgres
// outage mid-process). Executor errors are NOT returned as Go errors —
// they're persisted to the node_run + reflected in the JoinHook and
// the delivery is acked normally.
func (p *Processor) Process(ctx context.Context, d *queue.Delivery) (status string, err error) {
	startedAt := p.now()
	j := d.Job
	logger := p.logger.With(
		"run_id", j.RunID.String(),
		"node_id", j.NodeID,
		"attempt", j.Attempt,
		"msg_id", d.MsgID,
	)
	logger.Info("processing job")

	// Sprint 11 / S11-05 (ADR-031): join the dispatcher's trace across the
	// Redis hop. ContextWithTraceParent rebases ctx onto the remote span the
	// engine/parent stamped on the job; the execute span (and every store /
	// ai-service call it parents) then nests under the run's trace. A node
	// with no traceparent (tracing off, or a legacy job) simply starts a root
	// span. Reassigning ctx makes the propagation flow to OnNodeSuccess →
	// child fan-out automatically.
	ctx = telemetry.ContextWithTraceParent(ctx, j.TraceParent)
	ctx, span := telemetry.Tracer().Start(ctx, "execute "+j.NodeID,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("helmsman.run_id", j.RunID.String()),
			attribute.String("helmsman.node_id", j.NodeID),
			attribute.Int("helmsman.attempt", j.Attempt),
		))
	defer func() {
		switch {
		case err != nil:
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		case status == store.NodeFailed:
			span.SetStatus(codes.Error, "node failed")
		}
		span.End()
	}()

	// Unknown-version sentinel from queue.decodeDelivery — DLQ + ack
	// instead of crashing. Sprint 5 keeps this minimal; S05-07 wires
	// the real DLQ producer.
	if j.RunID == uuid.Nil || j.NodeID == "" {
		logger.Warn("malformed job; acking without processing")
		return "", p.ackOrErr(ctx, d, logger)
	}

	// Look up the specific node_run row.
	nr, err := p.store.GetNodeRun(ctx, j.RunID, j.NodeID, j.Attempt)
	if err != nil {
		logger.Error("get node_run failed", "error", err.Error())
		// Don't ack — leave the message in PEL for reclaim. The actual
		// node may exist; this might be a transient Postgres blip.
		return "", err
	}

	// Idempotency: terminal → ack + no-op.
	if isTerminal(nr.Status) {
		logger.Info("node_run already terminal; ack no-op", "status", nr.Status)
		return nr.Status, p.ackOrErr(ctx, d, logger)
	}

	// Idempotency: if the run was already cancelled (a PEL reclaim
	// arrived after the gateway issued the cancel), short-circuit
	// without burning attempts or hitting the executor. The
	// canceller's "cancelled set" survives until ForgetRun, which
	// happens at finalisation in OnRunCancel.
	if p.canceller != nil && p.canceller.IsCancelled(j.RunID) {
		logger.Info("run already cancelled; ack without processing")
		// Best-effort persist as cancelled so the row's status doesn't
		// linger as `pending` after a reclaim.
		_ = p.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
			Status:        store.NodeCancelled,
			WorkerID:      p.workerID,
			ErrorClass:    exec.ClassCancelled,
			SetFinishedAt: true,
		})
		return store.NodeCancelled, p.ackOrErr(ctx, d, logger)
	}

	// Load run + workflow version + DAG.
	run, err := p.store.LoadRun(ctx, j.RunID)
	if err != nil {
		logger.Error("load run failed", "error", err.Error())
		return "", err
	}
	dg, err := p.loadDag(ctx, run.WorkflowID, run.VersionID)
	if err != nil {
		logger.Error("load dag failed", "error", err.Error())
		return "", err
	}
	node := findNode(dg, j.NodeID)
	if node == nil {
		// Schema drift: the DAG doesn't have the node the message refers
		// to. Treat as a permanent failure so the join semantics fire
		// and the run terminates — never crash.
		perm := exec.Permanentf(exec.ClassConfig, "worker: node %q not in dag version %s", j.NodeID, run.VersionID)
		logger.Error("node missing from dag; marking failed", "error", perm.Error())
		return p.fail(ctx, dg, j, nr, perm, logger, d)
	}
	span.SetAttributes(attribute.String("helmsman.node_type", node.Type))

	// Build Inputs from direct parents' outputs.
	inputs, err := p.buildInputs(ctx, dg, j.RunID, node)
	if err != nil {
		logger.Error("build inputs failed", "error", err.Error())
		return "", err
	}

	// Resolve config templates.
	resolved, err := exec.ResolveValue(node.Config, inputs)
	if err != nil {
		perm := exec.Permanent(exec.ClassTemplate, fmt.Errorf("template resolution: %w", err))
		return p.failPersistAndJoin(ctx, dg, j, nr, perm, nil, logger, d)
	}
	cfgMap, _ := resolved.(map[string]any)

	// Persist running + input. SetStartedAt only if the row doesn't
	// already carry a started_at — preserves the ORIGINAL start time
	// when an action.delay node (Sprint 6 S06-05) re-enters the
	// processor for a subsequent slice of its wait. Sets it locally
	// too so the executor sees the just-stamped time.
	setStarted := nr.StartedAt == nil
	inputJSON, _ := json.Marshal(cfgMap)
	if err := p.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
		Status:       store.NodeRunning,
		InputJSON:    inputJSON,
		WorkerID:     p.workerID,
		SetStartedAt: setStarted,
	}); err != nil {
		logger.Error("persist running failed", "error", err.Error())
		return "", err
	}
	if setStarted {
		nowT := p.now()
		nr.StartedAt = &nowT
	}

	// Sprint 11 / S11-04: resolve a credential reference (config.credentialId)
	// into the executor's config. Done AFTER input_json was persisted above so
	// the decrypted secret never lands in node_runs — only the credentialId
	// reference does. The injected header is request-side only (not echoed in
	// the executor's output).
	if err := p.injectCredential(ctx, run, cfgMap, logger); err != nil {
		return p.failPersistAndJoin(ctx, dg, j, nr, err, inputJSON, logger, d)
	}

	// Dispatch to the executor with the per-attempt timeout.
	executor, ok := p.registry.Get(node.Type)
	if !ok {
		perm := exec.Permanentf(exec.ClassConfig, "no executor registered for node type %q", node.Type)
		return p.failPersistAndJoin(ctx, dg, j, nr, perm, inputJSON, logger, d)
	}

	// Sprint 7 / S07-02: decode the run-level trigger payload once for
	// this job and thread the typed value into NodeView. trigger.* nodes
	// surface it as their output; non-trigger executors ignore it. A nil
	// run.TriggerPayload (legacy `engine run --input ...` CLI path)
	// stays nil here and trigger.manual falls back to its constructor
	// binding. Decode errors are non-fatal — we log + carry on with a
	// nil payload so a corrupt jsonb byte can't black-hole the run.
	var triggerPayload any
	if len(run.TriggerPayload) > 0 {
		if err := json.Unmarshal(run.TriggerPayload, &triggerPayload); err != nil {
			logger.Warn("trigger_payload unmarshal failed; proceeding with nil", "error", err.Error())
			triggerPayload = nil
		}
	}

	view := exec.NodeView{
		ID:             node.ID,
		Type:           node.Type,
		Config:         cfgMap,
		Attempt:        j.Attempt,
		StartedAt:      nr.StartedAt,
		TriggerPayload: triggerPayload,
	}
	// Compose the per-attempt timeout on top of the per-run cancel
	// watch. If the run gets cancelled mid-execute, watchCtx fires,
	// the timeout child sees it via context-chain propagation, and
	// the executor's ctx-aware code (action.http's req.Context) tears
	// down with context.Canceled.
	runCtx := ctx
	releaseWatch := func() {}
	if p.canceller != nil {
		runCtx, releaseWatch = p.canceller.WatchRun(ctx, j.RunID)
	}
	execCtx, cancelTimeout := context.WithTimeout(runCtx, p.nodeTimeout)
	out, execErr := safeExecute(execCtx, executor, view, inputs)
	cancelTimeout()
	releaseWatch()

	// Reschedule signal (S06-05): executor isn't ready to commit yet
	// — persist `delayed` + re-enqueue same attempt + ack. Treated as
	// a non-failure: doesn't burn the attempt counter, doesn't
	// classify as an error.
	if r, ok := exec.AsReschedule(execErr); ok {
		return p.persistDelayedAndReenqueue(ctx, j, nr, inputJSON, r.Delay, logger, d)
	}

	// Cancellation (S06-06): the executor stopped because the run was
	// cancelled. Take the cancel path — mark node cancelled, ask the
	// dispatcher to finalise the run as cancelled — instead of going
	// through the regular failure / DLQ flow.
	if execErr != nil && exec.Classify(execErr) == exec.ClassCancelled {
		return p.cancelNodeAndFinalize(ctx, j, nr, dg, execErr, append([]byte(nil), inputJSON...), logger, d)
	}

	dur := p.now().Sub(startedAt)
	if execErr != nil {
		var outBytes []byte
		if out != nil {
			outBytes, _ = json.Marshal(out)
		}
		logger.Info("node executed", "status", "failed", "duration_ms", dur.Milliseconds(), "error", execErr.Error())
		return p.failPersistAndJoin(ctx, dg, j, nr, execErr, append([]byte(nil), inputJSON...), logger, d, withOutputJSON(outBytes))
	}

	// Success.
	outBytes, _ := json.Marshal(out)
	if err := p.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
		Status:        store.NodeSuccess,
		InputJSON:     inputJSON,
		OutputJSON:    outBytes,
		WorkerID:      p.workerID,
		SetFinishedAt: true,
	}); err != nil {
		logger.Error("persist success failed", "error", err.Error())
		return "", err
	}
	if err := p.join.OnNodeSuccess(ctx, dg, j.RunID, j.NodeID); err != nil {
		// Join failures (Redis blip) leave the node_run as success but
		// the run won't advance. Return op error so the message stays in
		// PEL for reclaim.
		logger.Error("OnNodeSuccess failed", "error", err.Error())
		return store.NodeSuccess, err
	}
	logger.Info("node executed", "status", "success", "duration_ms", dur.Milliseconds())
	return store.NodeSuccess, p.ackOrErr(ctx, d, logger)
}

// injectCredential resolves config["credentialId"] (if present) into the
// executor's config: it loads the credential scoped to the run's workflow
// owner, decrypts it, and injects the secret per credential type. Returns a
// permanent error for a bad/missing/unsupported credential (the run should
// fail clearly rather than silently send no auth); a transient (DB) error
// otherwise. No-op when the node carries no credentialId.
//
// The secret is injected into cfg ONLY after input_json was persisted, so it
// is never written to node_runs. v1 supports type "bearer" (Authorization:
// Bearer <secret>) and "header" (Authorization: <secret>).
func (p *Processor) injectCredential(
	ctx context.Context, run *store.Run, cfg map[string]any, logger *slog.Logger,
) error {
	raw, ok := cfg["credentialId"]
	if !ok || raw == nil {
		return nil
	}
	credID, ok := raw.(string)
	if !ok || credID == "" {
		return nil
	}
	id, err := uuid.Parse(credID)
	if err != nil {
		return exec.Permanentf(exec.ClassConfig, "invalid credentialId %q", credID)
	}

	cred, err := p.store.GetCredentialForWorkflowOwner(ctx, run.WorkflowID, id)
	if errors.Is(err, store.ErrNotFound) {
		return exec.Permanentf(exec.ClassConfig, "credential %s not found or not owned by this workflow", credID)
	}
	if err != nil {
		return err // operational (e.g. DB blip) → transient retry
	}

	secret, err := credentials.Decrypt(cred.EncryptedValue)
	if err != nil {
		return exec.Permanent(exec.ClassConfig, fmt.Errorf("credential %s: %w", credID, err))
	}

	headers, _ := cfg["headers"].(map[string]any)
	if headers == nil {
		headers = map[string]any{}
	}
	switch cred.Type {
	case "bearer":
		headers["Authorization"] = "Bearer " + secret
	case "header":
		headers["Authorization"] = secret
	default:
		return exec.Permanentf(exec.ClassConfig, "unsupported credential type %q for node credential injection", cred.Type)
	}
	cfg["headers"] = headers
	logger.Debug("credential injected", "credential_id", credID, "type", cred.Type)
	return nil
}

// cancelNodeAndFinalize handles the S06-06 cancellation path. The
// node we just stopped is marked as `cancelled` (NOT failed — the
// executor didn't choose to fail; the user cancelled the run) and
// the dispatcher finalises the rest of the run.
func (p *Processor) cancelNodeAndFinalize(
	ctx context.Context, j jobs.Job, nr *store.NodeRun, _ *dag.Dag,
	cause error, inputJSON []byte,
	logger *slog.Logger, d *queue.Delivery,
) (string, error) {
	errMsg := ""
	if cause != nil {
		errMsg = cause.Error()
	}
	if err := p.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
		Status:        store.NodeCancelled,
		InputJSON:     inputJSON,
		Error:         errMsg,
		ErrorClass:    exec.ClassCancelled,
		WorkerID:      p.workerID,
		SetFinishedAt: true,
	}); err != nil {
		logger.Error("persist cancelled failed", "error", err.Error())
		return "", err
	}
	if err := p.join.OnRunCancel(ctx, j.RunID, cause); err != nil {
		logger.Error("OnRunCancel failed", "error", err.Error())
		// Leave delivery in PEL — the cancel will retry via reclaim.
		return store.NodeCancelled, err
	}
	if p.canceller != nil {
		p.canceller.ForgetRun(j.RunID)
	}
	logger.Info("node cancelled")
	return store.NodeCancelled, p.ackOrErr(ctx, d, logger)
}

// persistDelayedAndReenqueue handles a *Reschedule from an executor.
//
//	1. Persist the node_run row as `delayed` (NOT terminal) so the
//	   next delivery's idempotency check doesn't ack as a no-op.
//	2. Re-enqueue the SAME (run_id, node_id, attempt) via
//	   EnqueueAfter(delay) — Reschedule doesn't burn an attempt.
//	3. Ack the current delivery so this worker can serve other jobs.
//
// If anything goes wrong (Postgres write failure, no retry producer
// configured), we fall back to treating this as a permanent failure
// so the run terminates instead of hanging in PEL forever.
func (p *Processor) persistDelayedAndReenqueue(
	ctx context.Context, j jobs.Job, nr *store.NodeRun, inputJSON []byte,
	delay time.Duration, logger *slog.Logger, d *queue.Delivery,
) (string, error) {
	if p.producer == nil {
		// No producer means we can't re-enqueue — fall back to failure.
		perm := exec.Permanentf(exec.ClassConfig, "action.delay node %q: no producer configured to re-enqueue", j.NodeID)
		return p.failPersistAndJoin(ctx, nil, j, nr, perm, inputJSON, logger, d)
	}
	if err := p.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
		Status:    store.NodeDelayed,
		InputJSON: inputJSON,
		WorkerID:  p.workerID,
		// NOT SetFinishedAt — the node isn't terminal.
		// NOT SetStartedAt — keep the ORIGINAL start time so the next
		// delivery's executor sees a stable reference for "have I
		// waited long enough?".
	}); err != nil {
		logger.Error("persist delayed failed", "error", err.Error())
		return "", err
	}
	if _, err := p.producer.EnqueueAfter(ctx, jobs.New(j.RunID, j.NodeID, j.Attempt), delay); err != nil {
		logger.Error("enqueue delayed failed", "error", err.Error(), "delay_ms", delay.Milliseconds())
		perm := exec.Permanentf(exec.ClassConfig, "action.delay re-enqueue failed: %v", err)
		return p.failPersistAndJoin(ctx, nil, j, nr, perm, inputJSON, logger, d)
	}
	logger.Info("node reschedule",
		"attempt", j.Attempt,
		"delay_ms", delay.Milliseconds(),
	)
	return store.NodeDelayed, p.ackOrErr(ctx, d, logger)
}

// fail handles a failure detected BEFORE the executor was even called
// (e.g., schema-drift). Persists the failed row + drives join +
// acks.
func (p *Processor) fail(
	ctx context.Context, dg *dag.Dag, j jobs.Job, nr *store.NodeRun,
	cause error, logger *slog.Logger, d *queue.Delivery,
) (string, error) {
	return p.failPersistAndJoin(ctx, dg, j, nr, cause, nil, logger, d)
}

// failPersistAndJoin is the shared sad-path tail.
//
// Branches on (permanent? max attempts reached?):
//
//   - PermanentError, or attempt ≥ MaxAttempts, or no retry producer:
//     persist the failed row, write the message to the DLQ stream
//     (best-effort), call OnNodeFailure (marks remaining nodes skipped
//     + finalizes run), ack.
//
//   - Transient + attempt < MaxAttempts: persist the failed row,
//     INSERT a new pending node_run for attempt+1, re-enqueue with
//     attempt+1 (Sprint 5 retries immediately; Sprint 6 introduces
//     exponential backoff), ack.
//
//     The new pending row's INSERT is idempotent via the (run_id,
//     node_id, attempt) unique constraint — a parallel reclaim that
//     races to schedule the same retry gets ErrNotFound and the worker
//     acks without duplicate-enqueue.
func (p *Processor) failPersistAndJoin(
	ctx context.Context, dg *dag.Dag, j jobs.Job, nr *store.NodeRun,
	cause error, inputJSON []byte,
	logger *slog.Logger, d *queue.Delivery,
	opts ...failOpt,
) (string, error) {
	var outputJSON []byte
	for _, o := range opts {
		o(&outputJSON)
	}
	errMsg := ""
	if cause != nil {
		errMsg = cause.Error()
	}

	// First: persist THIS attempt as failed. Classify the cause so the
	// row records WHY the executor failed — Sprint 9's UI groups runs
	// by error_class.
	errClass := exec.Classify(cause)
	if err := p.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
		Status:        store.NodeFailed,
		InputJSON:     inputJSON,
		OutputJSON:    outputJSON,
		Error:         errMsg,
		ErrorClass:    errClass,
		WorkerID:      p.workerID,
		SetFinishedAt: true,
	}); err != nil {
		logger.Error("persist failure failed", "error", err.Error())
		return "", err
	}

	// Resolve per-node retry policy: per-node config.retry overrides
	// the worker-global backoff + maxAttempts (set from env at boot).
	bcfg, maxAttempts := resolveRetryConfig(dg, j.NodeID, p.backoffCfg, p.maxAttempts)
	permanent := cause != nil && exec.IsPermanent(cause)
	maxedOut := j.Attempt >= maxAttempts
	canRetry := !permanent && !maxedOut && p.producer != nil

	if canRetry {
		nextAttempt := j.Attempt + 1
		newNR, irr := p.store.InsertRetryNodeRun(ctx, j.RunID, j.NodeID, nr.NodeType, nextAttempt)
		switch {
		case irr == nil:
			// Successfully inserted the retry row → enqueue the new
			// attempt. ADR-016 promised Sprint 6 makes this a one-line
			// swap of Enqueue → EnqueueAfter; backoff.Delay computes
			// the wait based on the JUST-FAILED attempt number.
			delay := backoff.Delay(j.Attempt, bcfg)
			if _, err := p.producer.EnqueueAfter(ctx, jobs.New(j.RunID, j.NodeID, nextAttempt), delay); err != nil {
				logger.Error("enqueue retry failed", "error", err.Error(), "attempt", nextAttempt, "delay_ms", delay.Milliseconds())
				// Couldn't enqueue → no way to make progress. Fall through to DLQ.
				return p.dlqAndFinalize(ctx, dg, j, d, cause, "enqueue retry failed: "+err.Error(), logger)
			}
			logger.Info("transient failure: scheduled retry",
				"attempt", j.Attempt, "next_attempt", nextAttempt,
				"delay_ms", delay.Milliseconds(),
				"row_id", newNR.ID.String())
			return store.NodeFailed, p.ackOrErr(ctx, d, logger)
		case errors.Is(irr, store.ErrNotFound):
			// Another worker won the race. Ack and move on.
			logger.Info("retry already scheduled by peer; acking", "attempt", j.Attempt)
			return store.NodeFailed, p.ackOrErr(ctx, d, logger)
		default:
			logger.Error("insert retry row failed", "error", irr.Error())
			// Fall through to DLQ.
		}
	}

	// Permanent, or maxed out, or retry couldn't be scheduled → DLQ path.
	reason := "permanent error"
	switch {
	case permanent:
		reason = "permanent error: " + errMsg
	case maxedOut:
		reason = fmt.Sprintf("max attempts (%d) exceeded: %s", maxAttempts, errMsg)
	}
	return p.dlqAndFinalize(ctx, dg, j, d, cause, reason, logger)
}

// dlqAndFinalize writes the delivery's raw bytes to the DLQ stream
// (best-effort), drives Dispatcher.OnNodeFailure (which marks remaining
// nodes skipped + sets runs.status = failed), and acks the delivery.
func (p *Processor) dlqAndFinalize(
	ctx context.Context, _ *dag.Dag, j jobs.Job, d *queue.Delivery,
	cause error, reason string, logger *slog.Logger,
) (string, error) {
	if p.producer != nil {
		if _, err := p.producer.EnqueueDLQ(ctx, d.Raw, reason); err != nil {
			// Don't block run finalization on DLQ failure — the failure
			// is already persisted in node_runs.
			logger.Error("DLQ enqueue failed (continuing)", "error", err.Error())
		}
	}
	if err := p.join.OnNodeFailure(ctx, j.RunID, j.NodeID, cause); err != nil {
		logger.Error("OnNodeFailure failed", "error", err.Error())
		return store.NodeFailed, err
	}
	logger.Info("node terminally failed", "reason", reason)
	return store.NodeFailed, p.ackOrErr(ctx, d, logger)
}

type failOpt func(*[]byte)

func withOutputJSON(b []byte) failOpt {
	return func(p *[]byte) { *p = b }
}

func (p *Processor) ackOrErr(ctx context.Context, d *queue.Delivery, logger *slog.Logger) error {
	if err := d.Ack(ctx); err != nil {
		logger.Error("ack failed", "error", err.Error())
		return err
	}
	return nil
}

// buildInputs loads every node_run for the run, finds the rows whose
// node IDs are direct parents of `node`, and assembles an
// exec.Inputs map from their decoded output_json.
func (p *Processor) buildInputs(ctx context.Context, dg *dag.Dag, runID uuid.UUID, node *dag.Node) (exec.Inputs, error) {
	parents := parentsOf(dg, node.ID)
	if len(parents) == 0 {
		return exec.Inputs{}, nil
	}
	parentSet := make(map[string]struct{}, len(parents))
	for _, p := range parents {
		parentSet[p] = struct{}{}
	}

	nrs, err := p.store.LoadNodeRuns(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("worker: load node_runs: %w", err)
	}
	inputs := make(exec.Inputs, len(parents))
	for _, nr := range nrs {
		if _, ok := parentSet[nr.NodeID]; !ok {
			continue
		}
		if len(nr.OutputJSON) == 0 {
			// Parent hasn't written output yet. The dispatcher's pending-
			// parent counter should prevent this — surface as op error.
			return nil, fmt.Errorf("worker: parent %s has no output_json yet", nr.NodeID)
		}
		var out exec.Output
		if err := json.Unmarshal(nr.OutputJSON, &out); err != nil {
			return nil, fmt.Errorf("worker: parent %s output unmarshal: %w", nr.NodeID, err)
		}
		inputs[nr.NodeID] = out
	}
	return inputs, nil
}

// loadDag fetches a workflow version (cache-on-hit) and returns the
// parsed *dag.Dag. The cache is keyed by versionID — versions are
// immutable so cache invalidation is moot.
func (p *Processor) loadDag(ctx context.Context, workflowID, versionID uuid.UUID) (*dag.Dag, error) {
	if cached, ok := p.dagCache.get(versionID); ok {
		return cached, nil
	}
	// Resolve by versionID via a load-by-workflow-then-filter. Simple;
	// versions are append-only so the filter is cheap.
	wv, err := p.lookupVersion(ctx, workflowID, versionID)
	if err != nil {
		return nil, err
	}
	dg, err := dag.ParseAndValidate(wv.DagJSON)
	if err != nil {
		return nil, fmt.Errorf("worker: parse dag: %w", err)
	}
	p.dagCache.put(versionID, dg)
	return dg, nil
}

// lookupVersion loads the specific version row referenced by a run.
// Store.LoadWorkflowVersion takes a version number, not an id;
// versions are immutable so loading by id requires a separate query.
// For simplicity we load the latest and assert the id matches —
// correct because a run.version_id ALWAYS points at the version that
// was latest at run-create time.
//
// Future: add Store.LoadWorkflowVersionByID for an O(1) lookup.
func (p *Processor) lookupVersion(ctx context.Context, workflowID, versionID uuid.UUID) (*store.WorkflowVersion, error) {
	wv, err := p.store.LoadWorkflowVersion(ctx, workflowID, 0)
	if err != nil {
		return nil, err
	}
	if wv.ID != versionID {
		// Workflow has a newer version than this run was created against.
		// Load by version number via binary search — but we don't have
		// LoadWorkflowVersionByID yet. For Sprint 5 we error out; a
		// production fix lands when the gateway adds workflow-version
		// editing in Sprint 9 and runs against historical versions
		// become real.
		return nil, fmt.Errorf("worker: workflow %s latest version (%s) differs from run's pinned version (%s); LoadWorkflowVersionByID not yet implemented", workflowID, wv.ID, versionID)
	}
	return wv, nil
}

func findNode(dg *dag.Dag, id string) *dag.Node {
	for i := range dg.Nodes {
		if dg.Nodes[i].ID == id {
			return &dg.Nodes[i]
		}
	}
	return nil
}

func parentsOf(dg *dag.Dag, childID string) []string {
	var out []string
	for _, e := range dg.Edges {
		if e.Target == childID {
			out = append(out, e.Source)
		}
	}
	return out
}

func isTerminal(s string) bool {
	return s == store.NodeSuccess ||
		s == store.NodeFailed ||
		s == store.NodeSkipped ||
		s == store.NodeCancelled
}

// safeExecute wraps executor.Execute with panic recovery so a buggy
// executor takes down only the single job, not the whole worker
// process. Recovered panics surface as permanent-config errors —
// retrying programmer bugs gets us nowhere, and the panic message
// shows up in the node_run row + DLQ for triage.
func safeExecute(ctx context.Context, e exec.Executor, view exec.NodeView, inputs exec.Inputs) (out exec.Output, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = exec.Permanentf(exec.ClassConfig, "executor panicked: %v", r)
			out = nil
		}
	}()
	return e.Execute(ctx, view, inputs)
}

// ─── tiny LRU-ish DAG cache ──────────────────────────────────────────────────
//
// Bounded map + insertion-order eviction. Not strict LRU but good
// enough for the hot-workflow case (one or two workflows dominate;
// they stay cached forever). Goroutine-safe.

type dagCache struct {
	mu    sync.Mutex
	max   int
	order []uuid.UUID
	by    map[uuid.UUID]*dag.Dag
}

func newDagCache(max int) *dagCache {
	return &dagCache{max: max, by: make(map[uuid.UUID]*dag.Dag, max)}
}

func (c *dagCache) get(id uuid.UUID) (*dag.Dag, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.by[id]
	return d, ok
}

func (c *dagCache) put(id uuid.UUID, d *dag.Dag) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.by[id]; exists {
		c.by[id] = d
		return
	}
	if len(c.order) >= c.max {
		evict := c.order[0]
		c.order = c.order[1:]
		delete(c.by, evict)
	}
	c.order = append(c.order, id)
	c.by[id] = d
}

// resolveRetryConfig merges the worker-global backoff config + maxAttempts
// with the per-node `config.retry` block, if present. The per-node
// override only adjusts fields that are explicitly set; absent fields
// keep the global default.
//
// Per-node schema (validated by the shared-types zod):
//
//	"retry": {
//	  "maxAttempts": 5,
//	  "baseDelayMs": 500,
//	  "maxDelayMs":  10000
//	}
//
// Reading happens at retry-decision time (per-attempt) so a workflow
// version bump that changes retry policy takes effect on the very next
// retry without restarting workers.
func resolveRetryConfig(dg *dag.Dag, nodeID string, global backoff.Config, globalMax int) (backoff.Config, int) {
	cfg := global
	maxAttempts := globalMax
	node := findNode(dg, nodeID)
	if node == nil {
		return cfg, maxAttempts
	}
	rawRetry, ok := node.Config["retry"]
	if !ok {
		return cfg, maxAttempts
	}
	retryMap, ok := rawRetry.(map[string]any)
	if !ok {
		return cfg, maxAttempts
	}
	if v, ok := numericFrom(retryMap["maxAttempts"]); ok && v >= 1 {
		maxAttempts = int(v)
	}
	if v, ok := numericFrom(retryMap["baseDelayMs"]); ok && v > 0 {
		cfg.Base = time.Duration(v) * time.Millisecond
	}
	if v, ok := numericFrom(retryMap["maxDelayMs"]); ok && v > 0 {
		cfg.MaxDelay = time.Duration(v) * time.Millisecond
	}
	return cfg, maxAttempts
}

// numericFrom accepts the three numeric shapes a JSON-decoded config
// can land as: float64 (the json package default), json.Number, and
// int. Returns the value as float64 + ok.
func numericFrom(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// Compile-time satisfies-interface checks. Keeps the runner Dispatcher
// safely droppable into the JoinHook param.
var _ JoinHook = (*runner.Dispatcher)(nil)
var _ error = errors.New("compile-check") //nolint:errcheck // sanity reference
