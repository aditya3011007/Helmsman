/** Client-side runs API — calls the Next BFF (`/api/runs`). */

import type { Dag } from "@helmsman/shared-types";

export interface RunListItem {
  id: string;
  workflow_id: string;
  workflow_name: string;
  status: string;
  trigger_type: string;
  started_at: string | null;
  finished_at: string | null;
}

export interface NodeRun {
  id: string;
  node_id: string;
  node_type: string;
  status: string;
  attempt: number;
  started_at: string | null;
  finished_at: string | null;
  error: string | null;
  error_class: string | null;
  // Per-node I/O (Sprint 10 / S10-05). Present from GET /runs/:id; not carried
  // on the lean live-event envelopes (refetched from the query instead).
  input_json?: unknown;
  output_json?: unknown;
}

export interface RunDetail {
  run: {
    id: string;
    workflow_id: string;
    status: string;
    trigger_type: string;
    started_at: string | null;
    finished_at: string | null;
    error: string | null;
  };
  // The DAG of the run's pinned version (for the live canvas). Null if the
  // version row was deleted.
  dag: Dag | null;
  node_runs: NodeRun[];
}

export async function listRuns(): Promise<RunListItem[]> {
  const res = await fetch("/api/runs");
  if (!res.ok) throw new Error(`Failed to load runs (${res.status})`);
  return (await res.json()).runs;
}

export async function getRun(id: string): Promise<RunDetail> {
  const res = await fetch(`/api/runs/${id}`);
  if (!res.ok) throw new Error(`Failed to load run (${res.status})`);
  return res.json();
}
