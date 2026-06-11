import type { Dag } from "@helmsman/shared-types";

/** Client-side workflow API — calls the Next BFF (`/api/workflows`), never the
 * gateway directly (the token stays server-side, ADR-025). */

export interface WorkflowSummary {
  id: string;
  name: string;
  current_version: number;
  created_at: string;
  updated_at: string;
}

export interface WorkflowDetail {
  workflow: { id: string; name: string; created_at: string; updated_at: string };
  version: { version: number; dag_json: Dag; created_at: string } | null;
}

export interface ValidationError {
  code: string;
  message: string;
  nodes?: string[];
}

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
    public validation?: ValidationError[],
  ) {
    super(message);
  }
}

async function parseError(res: Response): Promise<never> {
  const data = await res.json().catch(() => ({}));
  if (data?.error === "invalid_dag" && Array.isArray(data.errors)) {
    throw new ApiError(res.status, "The workflow is invalid.", data.errors);
  }
  throw new ApiError(res.status, data?.message ?? data?.error ?? `Request failed (${res.status})`);
}

export async function listWorkflows(): Promise<WorkflowSummary[]> {
  const res = await fetch("/api/workflows");
  if (!res.ok) return parseError(res);
  return (await res.json()).workflows;
}

export async function getWorkflow(id: string): Promise<WorkflowDetail> {
  const res = await fetch(`/api/workflows/${id}`);
  if (!res.ok) return parseError(res);
  return res.json();
}

export async function createWorkflow(name: string, dag: Dag): Promise<{ id: string }> {
  const res = await fetch("/api/workflows", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ name, dag }),
  });
  if (!res.ok) return parseError(res);
  return (await res.json()).workflow;
}

export async function updateWorkflow(id: string, name: string, dag: Dag): Promise<void> {
  const res = await fetch(`/api/workflows/${id}`, {
    method: "PUT",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ name, dag }),
  });
  if (!res.ok) return parseError(res);
}

export async function deleteWorkflow(id: string): Promise<void> {
  const res = await fetch(`/api/workflows/${id}`, { method: "DELETE" });
  if (!res.ok) return parseError(res);
}

/** Manually trigger a run of the workflow's latest saved version (Sprint 10).
 * Returns the new run_id; the caller opens the live run view for it. */
export async function runWorkflow(id: string): Promise<{ run_id: string }> {
  const res = await fetch(`/api/workflows/${id}/run`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: "{}",
  });
  if (!res.ok) return parseError(res);
  return res.json();
}
