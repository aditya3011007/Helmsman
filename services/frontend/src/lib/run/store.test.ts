import { beforeEach, describe, expect, it } from "vitest";

import {
  isTerminalStatus,
  type NodeEventEnvelope,
  type RunEventEnvelope,
  type RunSnapshot,
  useRunStore,
} from "./store";

const RUN = "11111111-1111-1111-1111-111111111111";

function resetStore() {
  useRunStore.setState({
    runId: null,
    status: null,
    error: null,
    startedAt: null,
    finishedAt: null,
    nodes: {},
    connection: "idle",
  });
}

function nodeEvent(p: Partial<NodeEventEnvelope>): NodeEventEnvelope {
  return {
    kind: "node",
    run_id: RUN,
    node_id: "n1",
    node_type: "trigger.manual",
    status: "running",
    attempt: 1,
    started_at: "2026-06-10T00:00:00Z",
    finished_at: null,
    ts: "2026-06-10T00:00:00Z",
    ...p,
  };
}

describe("run store", () => {
  beforeEach(resetStore);

  it("seeds nodes + run status from a snapshot", () => {
    const snap: RunSnapshot = {
      run: {
        id: RUN,
        workflow_id: "wf",
        status: "running",
        trigger_type: "manual",
        started_at: "2026-06-10T00:00:00Z",
        finished_at: null,
        error: null,
      },
      node_runs: [
        {
          id: "nr1",
          node_id: "n1",
          node_type: "trigger.manual",
          status: "success",
          attempt: 1,
          started_at: "2026-06-10T00:00:00Z",
          finished_at: "2026-06-10T00:00:01Z",
          error: null,
          error_class: null,
        },
      ],
    };
    useRunStore.getState().applySnapshot(snap);
    const s = useRunStore.getState();
    expect(s.runId).toBe(RUN);
    expect(s.status).toBe("running");
    expect(s.nodes.n1.status).toBe("success");
  });

  it("applies node deltas in order", () => {
    const store = useRunStore.getState();
    store.applyNodeEvent(nodeEvent({ status: "running" }));
    expect(useRunStore.getState().nodes.n1.status).toBe("running");
    store.applyNodeEvent(
      nodeEvent({ status: "success", finished_at: "2026-06-10T00:00:02Z" }),
    );
    expect(useRunStore.getState().nodes.n1.status).toBe("success");
    expect(useRunStore.getState().nodes.n1.finished_at).toBe(
      "2026-06-10T00:00:02Z",
    );
  });

  it("does not regress a terminal node back to running (out-of-order guard)", () => {
    const store = useRunStore.getState();
    store.applyNodeEvent(nodeEvent({ status: "success" }));
    // A late-arriving 'running' event for the same node must be ignored.
    store.applyNodeEvent(nodeEvent({ status: "running" }));
    expect(useRunStore.getState().nodes.n1.status).toBe("success");
  });

  it("records error + error_class on a failed node", () => {
    useRunStore.getState().applyNodeEvent(
      nodeEvent({
        status: "failed",
        error: "boom",
        error_class: "template",
        finished_at: "2026-06-10T00:00:03Z",
      }),
    );
    const n = useRunStore.getState().nodes.n1;
    expect(n.status).toBe("failed");
    expect(n.error).toBe("boom");
    expect(n.error_class).toBe("template");
  });

  it("applies a terminal run event and won't be clobbered by a stale one", () => {
    const store = useRunStore.getState();
    const failed: RunEventEnvelope = {
      kind: "run",
      run_id: RUN,
      status: "failed",
      started_at: "2026-06-10T00:00:00Z",
      finished_at: "2026-06-10T00:00:05Z",
      error: "nope",
      ts: "2026-06-10T00:00:05Z",
    };
    store.applyRunEvent(failed);
    expect(useRunStore.getState().status).toBe("failed");
    // A stale 'running' must not overwrite the terminal status.
    store.applyRunEvent({ ...failed, status: "running", error: undefined });
    expect(useRunStore.getState().status).toBe("failed");
  });

  it("isTerminalStatus classifies correctly", () => {
    expect(isTerminalStatus("success")).toBe(true);
    expect(isTerminalStatus("failed")).toBe(true);
    expect(isTerminalStatus("running")).toBe(false);
    expect(isTerminalStatus(null)).toBe(false);
  });
});
