/** Client-side runs API — calls the Next BFF (`/api/runs`). */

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
