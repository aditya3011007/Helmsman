import type { PoolClient } from 'pg';
import type { Dag } from '@helmsman/shared-types';
import { maybeOne, query, tx } from './query.js';

export interface WorkflowRow {
  id: string;
  user_id: string;
  name: string;
  created_at: Date;
  updated_at: Date;
}

export interface WorkflowSummaryRow extends WorkflowRow {
  current_version: number;
}

export interface WorkflowVersionRow {
  id: string;
  workflow_id: string;
  version: number;
  dag_json: Dag;
  created_at: Date;
}

/** Create workflow + first version atomically. Returns both. */
export async function createWorkflowWithVersion(
  userId: string,
  name: string,
  dag: Dag,
): Promise<{ workflow: WorkflowRow; version: WorkflowVersionRow }> {
  return tx(async (client) => {
    const wf = await insertWorkflow(client, userId, name);
    const ver = await insertVersion(client, wf.id, 1, dag);
    return { workflow: wf, version: ver };
  });
}

/** List the authed user's workflows, latest-first, with their current version number. */
export async function listWorkflowsForUser(userId: string): Promise<WorkflowSummaryRow[]> {
  return query<WorkflowSummaryRow>(
    `SELECT w.id, w.user_id, w.name, w.created_at, w.updated_at,
            COALESCE(MAX(v.version), 0)::int AS current_version
       FROM workflows w
       LEFT JOIN workflow_versions v ON v.workflow_id = w.id
      WHERE w.user_id = $1
      GROUP BY w.id
      ORDER BY w.updated_at DESC`,
    [userId],
  );
}

/** Fetch a workflow owned by `userId`. Returns undefined if not found or not owned. */
export async function getWorkflowForUser(
  userId: string,
  workflowId: string,
): Promise<WorkflowRow | undefined> {
  return maybeOne<WorkflowRow>(
    `SELECT id, user_id, name, created_at, updated_at
       FROM workflows
      WHERE id = $1 AND user_id = $2`,
    [workflowId, userId],
  );
}

/** Fetch the latest version row for a workflow. */
export async function getLatestVersion(
  workflowId: string,
): Promise<WorkflowVersionRow | undefined> {
  return maybeOne<WorkflowVersionRow>(
    `SELECT id, workflow_id, version, dag_json, created_at
       FROM workflow_versions
      WHERE workflow_id = $1
      ORDER BY version DESC
      LIMIT 1`,
    [workflowId],
  );
}

/** List version metadata (no dag_json payload). */
export async function listVersions(
  workflowId: string,
): Promise<Array<{ version: number; created_at: Date }>> {
  return query<{ version: number; created_at: Date }>(
    `SELECT version, created_at
       FROM workflow_versions
      WHERE workflow_id = $1
      ORDER BY version DESC`,
    [workflowId],
  );
}

/** Fetch a specific version with its dag_json. */
export async function getVersion(
  workflowId: string,
  versionNumber: number,
): Promise<WorkflowVersionRow | undefined> {
  return maybeOne<WorkflowVersionRow>(
    `SELECT id, workflow_id, version, dag_json, created_at
       FROM workflow_versions
      WHERE workflow_id = $1 AND version = $2`,
    [workflowId, versionNumber],
  );
}

/**
 * Snapshot a new version of `workflowId`. If `name` is provided, the workflow
 * row's name is updated atomically with the new version insert.
 */
export async function snapshotNewVersion(
  workflowId: string,
  dag: Dag,
  name?: string,
): Promise<WorkflowVersionRow> {
  return tx(async (client) => {
    // Lock the workflow row so concurrent PUTs don't race on max(version).
    const wf = await client.query<{ id: string }>(
      `SELECT id FROM workflows WHERE id = $1 FOR UPDATE`,
      [workflowId],
    );
    if (wf.rowCount === 0) {
      throw new Error('Workflow not found');
    }
    const max = await client.query<{ max_version: number | null }>(
      `SELECT MAX(version)::int AS max_version
         FROM workflow_versions
        WHERE workflow_id = $1`,
      [workflowId],
    );
    const next = (max.rows[0]?.max_version ?? 0) + 1;
    const inserted = await insertVersion(client, workflowId, next, dag);

    if (name !== undefined) {
      await client.query(`UPDATE workflows SET name = $1 WHERE id = $2`, [name, workflowId]);
    } else {
      // Bump updated_at so list ordering reflects the change.
      await client.query(`UPDATE workflows SET updated_at = now() WHERE id = $1`, [workflowId]);
    }
    return inserted;
  });
}

/** Delete a workflow. CASCADEs to workflow_versions. Returns true if a row was removed. */
export async function deleteWorkflow(userId: string, workflowId: string): Promise<boolean> {
  const result = await query<{ id: string }>(
    `DELETE FROM workflows WHERE id = $1 AND user_id = $2 RETURNING id`,
    [workflowId, userId],
  );
  return result.length > 0;
}

// ─── internals ──────────────────────────────────────────────────────────────

async function insertWorkflow(
  client: PoolClient,
  userId: string,
  name: string,
): Promise<WorkflowRow> {
  const result = await client.query<WorkflowRow>(
    `INSERT INTO workflows (user_id, name)
     VALUES ($1, $2)
     RETURNING id, user_id, name, created_at, updated_at`,
    [userId, name],
  );
  return result.rows[0]!;
}

async function insertVersion(
  client: PoolClient,
  workflowId: string,
  version: number,
  dag: Dag,
): Promise<WorkflowVersionRow> {
  const result = await client.query<WorkflowVersionRow>(
    `INSERT INTO workflow_versions (workflow_id, version, dag_json)
     VALUES ($1, $2, $3::jsonb)
     RETURNING id, workflow_id, version, dag_json, created_at`,
    [workflowId, version, JSON.stringify(dag)],
  );
  return result.rows[0]!;
}

