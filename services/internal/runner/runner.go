// Package runner is the engine's orchestration layer: given a *dag.Dag
// and the pending node_runs seeded by store.CreateRun, it walks the
// topo levels, resolves each node's templated config against upstream
// outputs, dispatches to the executor in the registry, persists I/O +
// status transitions, and marks the run terminal.
//
// Sprint 4 ships a sequential walker: nodes inside a topo level are
// executed one after the other. Sprint 6 will swap the inner loop for
// a parallel-branch dispatcher without changing the Run signature —
// that's the point of carrying topo levels through to here.
package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/store"
)

// Storer is the narrow Postgres surface the runner needs. Production
// callers pass *store.Store; tests pass a fake. Keeping this here (not
// in internal/store) inverts the dependency so the store package stays
// orchestration-free.
type Storer interface {
	UpdateNodeRun(ctx context.Context, id uuid.UUID, p store.UpdateNodeRunParams) error
	FinishRun(ctx context.Context, runID uuid.UUID, status, errMsg string) error
}

// Runner is constructed once per engine process and reused across runs.
// It carries no per-run state — that lives in local variables inside Run.
type Runner struct {
	store    Storer
	registry *exec.Registry
	now      func() time.Time // injectable for deterministic tests
}

// New returns a Runner backed by the supplied store and registry.
func New(s Storer, r *exec.Registry) *Runner {
	return &Runner{store: s, registry: r, now: time.Now}
}

// NodeResult is one node's per-run aggregate: the status we persisted
// and the executor's error (if any). Returned in the per-run summary
// so the CLI can print a one-liner per node.
type NodeResult struct {
	NodeID   string
	NodeType string
	Status   string
	Output   exec.Output
	Error    error
	Duration time.Duration
}

// RunResult is the per-run summary the CLI consumes.
type RunResult struct {
	RunID    uuid.UUID
	Status   string // store.RunSuccess or store.RunFailed
	Error    error  // non-nil when Status == failed; the first node's error
	Nodes    []NodeResult
	Duration time.Duration
}

// RunInProcess executes dag end-to-end, in-process, sequentially —
// without going through the Redis-Streams job queue or the worker
// pool. Kept after Sprint 5's distributed rewrite (S05-03) as a test
// harness: unit tests that drive the engine without spinning up Redis
// + workers call this method.
//
// Production callers should use the distributed path via
// (*Dispatcher).Start (see dispatcher.go); the engine CLI's `engine
// run` subcommand uses that path.
//
// On the first node failure, every still-pending node is marked
// skipped and the run is marked failed with the offending node's error
// as the run.error. Returns a non-nil RunResult even on failure so the
// CLI has a uniform shape to print.
func (r *Runner) RunInProcess(ctx context.Context, run *store.Run, d *dag.Dag, nodeRuns []*store.NodeRun) (*RunResult, error) {
	startedAt := r.now()
	result := &RunResult{RunID: run.ID, Status: store.RunSuccess, Nodes: make([]NodeResult, 0, len(d.Nodes))}

	// Index the DAG nodes + node-runs by ID for O(1) lookup.
	nodeByID := make(map[string]*dag.Node, len(d.Nodes))
	for i := range d.Nodes {
		nodeByID[d.Nodes[i].ID] = &d.Nodes[i]
	}
	nrByID := make(map[string]*store.NodeRun, len(nodeRuns))
	for _, nr := range nodeRuns {
		nrByID[nr.NodeID] = nr
	}

	// Parents map (target → list of source IDs). Used to build Inputs
	// for each executor call.
	parents := make(map[string][]string, len(d.Nodes))
	for _, e := range d.Edges {
		parents[e.Target] = append(parents[e.Target], e.Source)
	}

	levels, err := dag.TopoLevels(d)
	if err != nil {
		// Should not happen — parser caught cycles before we got here.
		// Surface as a permanent op error and fail the run.
		return r.failWithOpError(ctx, run, result, nodeRuns, fmt.Errorf("topo: %w", err))
	}

	// outputs keyed by node id, populated as nodes succeed. Feeds the
	// template resolver for downstream nodes.
	outputs := make(map[string]exec.Output, len(d.Nodes))

	for _, level := range levels {
		for _, nodeID := range level {
			node, nr := nodeByID[nodeID], nrByID[nodeID]
			if node == nil || nr == nil {
				return r.failWithOpError(ctx, run, result, nodeRuns,
					fmt.Errorf("runner: node %q in topo but not in dag/nodeRuns", nodeID))
			}

			nodeStart := r.now()
			res := r.executeOne(ctx, node, nr, parents, outputs)
			res.Duration = r.now().Sub(nodeStart)
			result.Nodes = append(result.Nodes, res)

			if res.Error != nil {
				// First failure stops the run. Mark remaining still-pending
				// nodes as skipped (best-effort — log but don't error).
				r.markRemainingSkipped(ctx, result.Nodes, nrByID, levels)
				result.Status = store.RunFailed
				result.Error = res.Error
				result.Duration = r.now().Sub(startedAt)
				if err := r.store.FinishRun(ctx, run.ID, store.RunFailed, res.Error.Error()); err != nil {
					return result, fmt.Errorf("runner: finish run (failed): %w", err)
				}
				return result, nil
			}

			outputs[nodeID] = res.Output
		}
	}

	result.Duration = r.now().Sub(startedAt)
	if err := r.store.FinishRun(ctx, run.ID, store.RunSuccess, ""); err != nil {
		return result, fmt.Errorf("runner: finish run (success): %w", err)
	}
	return result, nil
}

// executeOne runs the single node: resolve config templates, persist
// input + running transition, call the executor, persist output +
// terminal status. Returns the NodeResult; any error in the result is
// the executor's error (NOT an operational error from the store).
func (r *Runner) executeOne(
	ctx context.Context,
	node *dag.Node,
	nr *store.NodeRun,
	parents map[string][]string,
	outputs map[string]exec.Output,
) NodeResult {
	res := NodeResult{NodeID: node.ID, NodeType: node.Type}

	// Build inputs from direct parents.
	inputs := make(exec.Inputs, len(parents[node.ID]))
	for _, pID := range parents[node.ID] {
		if out, ok := outputs[pID]; ok {
			inputs[pID] = out
		}
	}

	// Resolve config templates.
	resolved, err := exec.ResolveValue(node.Config, inputs)
	if err != nil {
		// Template-resolution failure is permanent (workflow is broken).
		permErr := exec.Permanent(exec.ClassTemplate, fmt.Errorf("template resolution: %w", err))
		r.persistTerminal(ctx, nr, store.NodeFailed, nil, nil, permErr)
		res.Error = permErr
		return res
	}
	resolvedMap, _ := resolved.(map[string]any)

	// Persist input + transition to running.
	inputJSON, _ := json.Marshal(resolvedMap)
	if err := r.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
		Status:       store.NodeRunning,
		InputJSON:    inputJSON,
		SetStartedAt: true,
	}); err != nil {
		// Store failures bubble up as the node's error.
		res.Error = fmt.Errorf("persist running: %w", err)
		return res
	}

	// Dispatch to the executor.
	executor, ok := r.registry.Get(node.Type)
	if !ok {
		permErr := exec.Permanentf(exec.ClassConfig, "no executor registered for node type %q", node.Type)
		r.persistTerminal(ctx, nr, store.NodeFailed, inputJSON, nil, permErr)
		res.Error = permErr
		return res
	}

	view := exec.NodeView{ID: node.ID, Type: node.Type, Config: resolvedMap}
	out, execErr := executor.Execute(ctx, view, inputs)
	if execErr != nil {
		// Persist whatever partial output the executor returned (some
		// executors like action.http return both an output AND an error
		// for 4xx/5xx responses) plus the error message.
		var outBytes []byte
		if out != nil {
			outBytes, _ = json.Marshal(out)
		}
		r.persistTerminal(ctx, nr, store.NodeFailed, inputJSON, outBytes, execErr)
		res.Output = out
		res.Error = execErr
		return res
	}

	outputBytes, _ := json.Marshal(out)
	r.persistTerminal(ctx, nr, store.NodeSuccess, inputJSON, outputBytes, nil)
	res.Output = out
	return res
}

// persistTerminal writes the final node_runs row for one node. Store
// errors are silently swallowed here — they'll show up in the run's
// terminal write attempt — because by this point the executor has
// already finished and we want to keep the run progressing.
func (r *Runner) persistTerminal(
	ctx context.Context, nr *store.NodeRun, status string,
	inputJSON, outputJSON []byte, err error,
) {
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	_ = r.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
		Status:        status,
		InputJSON:     inputJSON,
		OutputJSON:    outputJSON,
		Error:         errMsg,
		SetFinishedAt: true,
	})
}

// markRemainingSkipped flips every node_run still in pending state to
// skipped. Called after the first failure. Errors are logged-via-
// nothing here (the run is already failing); the failing node's error
// is what the user sees.
func (r *Runner) markRemainingSkipped(
	ctx context.Context, executed []NodeResult, nrByID map[string]*store.NodeRun, levels [][]string,
) {
	executedSet := make(map[string]struct{}, len(executed))
	for _, e := range executed {
		executedSet[e.NodeID] = struct{}{}
	}
	for _, level := range levels {
		for _, nodeID := range level {
			if _, ran := executedSet[nodeID]; ran {
				continue
			}
			nr := nrByID[nodeID]
			if nr == nil {
				continue
			}
			_ = r.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
				Status:        store.NodeSkipped,
				SetFinishedAt: true,
			})
		}
	}
}

// failWithOpError handles unrecoverable runner errors (topo failure on
// a graph that should already have been validated, missing executor
// for a registered type, etc.). Marks the run failed and returns the
// op error so the CLI can exit with status 2 (operational).
func (r *Runner) failWithOpError(
	ctx context.Context, run *store.Run, result *RunResult, nodeRuns []*store.NodeRun, opErr error,
) (*RunResult, error) {
	// Skip every node — they never started.
	for _, nr := range nodeRuns {
		_ = r.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
			Status:        store.NodeSkipped,
			SetFinishedAt: true,
		})
	}
	result.Status = store.RunFailed
	result.Error = opErr
	_ = r.store.FinishRun(ctx, run.ID, store.RunFailed, opErr.Error())
	return result, opErr
}
