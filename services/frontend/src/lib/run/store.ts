import { create } from "zustand";

import type { NodeRun, RunDetail } from "@/lib/api/runs";

/**
 * Sprint 10 / S10-02 — live run store.
 *
 * A focused Zustand store (separate from the editor working-copy store,
 * ADR-026) holding the live state of a single run: per-node status/timing
 * keyed by node_id, plus the run-level status. Fed by the WebSocket client
 * (useRunSocket): a `run:snapshot` seeds it, then `run:event` deltas layer
 * on top.
 */

export type ConnectionState =
  | "idle"
  | "connecting"
  | "connected"
  | "reconnecting"
  | "disconnected";

export interface LiveNode {
  node_id: string;
  node_type: string;
  status: string;
  attempt: number;
  started_at: string | null;
  finished_at: string | null;
  error: string | null;
  error_class: string | null;
}

/** Node-event envelope from the gateway (ADR-028). */
export interface NodeEventEnvelope {
  kind: "node";
  run_id: string;
  node_id: string;
  node_type: string;
  status: string;
  attempt: number;
  started_at: string | null;
  finished_at: string | null;
  error?: string;
  error_class?: string;
  ts: string;
}

/** Run-event envelope from the gateway (ADR-028). */
export interface RunEventEnvelope {
  kind: "run";
  run_id: string;
  status: string;
  started_at: string | null;
  finished_at: string | null;
  error?: string;
  ts: string;
}

export interface RunSnapshot {
  run: RunDetail["run"];
  node_runs: NodeRun[];
}

const TERMINAL = new Set(["success", "failed", "skipped", "cancelled"]);

interface RunStore {
  runId: string | null;
  status: string | null;
  error: string | null;
  startedAt: string | null;
  finishedAt: string | null;
  nodes: Record<string, LiveNode>;
  connection: ConnectionState;

  reset: (runId: string) => void;
  setConnection: (c: ConnectionState) => void;
  applySnapshot: (snap: RunSnapshot) => void;
  applyNodeEvent: (e: NodeEventEnvelope) => void;
  applyRunEvent: (e: RunEventEnvelope) => void;
}

function nodeFromEvent(e: NodeEventEnvelope, prev?: LiveNode): LiveNode {
  return {
    node_id: e.node_id,
    node_type: e.node_type || prev?.node_type || "",
    status: e.status,
    attempt: e.attempt,
    started_at: e.started_at,
    finished_at: e.finished_at,
    error: e.error ?? null,
    error_class: e.error_class ?? null,
  };
}

export const useRunStore = create<RunStore>((set) => ({
  runId: null,
  status: null,
  error: null,
  startedAt: null,
  finishedAt: null,
  nodes: {},
  connection: "idle",

  reset: (runId) =>
    set({
      runId,
      status: null,
      error: null,
      startedAt: null,
      finishedAt: null,
      nodes: {},
      connection: "connecting",
    }),

  setConnection: (connection) => set({ connection }),

  applySnapshot: (snap) =>
    set(() => {
      const nodes: Record<string, LiveNode> = {};
      for (const n of snap.node_runs) {
        nodes[n.node_id] = {
          node_id: n.node_id,
          node_type: n.node_type,
          status: n.status,
          attempt: n.attempt,
          started_at: n.started_at,
          finished_at: n.finished_at,
          error: n.error,
          error_class: n.error_class,
        };
      }
      return {
        runId: snap.run.id,
        status: snap.run.status,
        error: snap.run.error,
        startedAt: snap.run.started_at,
        finishedAt: snap.run.finished_at,
        nodes,
      };
    }),

  applyNodeEvent: (e) =>
    set((s) => {
      const prev = s.nodes[e.node_id];
      // Guard: never regress a node that already reached a terminal status
      // back to a non-terminal one (events can arrive slightly out of order
      // across worker replicas; the persisted row + snapshot are the truth).
      if (prev && TERMINAL.has(prev.status) && !TERMINAL.has(e.status)) {
        return s;
      }
      return { nodes: { ...s.nodes, [e.node_id]: nodeFromEvent(e, prev) } };
    }),

  applyRunEvent: (e) =>
    set((s) => {
      // Don't let a stale non-terminal run event clobber a terminal one.
      if (s.status && TERMINAL.has(s.status) && !TERMINAL.has(e.status)) {
        return s;
      }
      return {
        status: e.status,
        error: e.error ?? null,
        startedAt: e.started_at ?? s.startedAt,
        finishedAt: e.finished_at ?? s.finishedAt,
      };
    }),
}));

/** True when a status is terminal (no further live updates expected). */
export function isTerminalStatus(status: string | null | undefined): boolean {
  return !!status && TERMINAL.has(status);
}
