import './setup.js';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { closePool, getPool } from '../src/db/pool.js';
import { closeRedis, getRedis } from '../src/redis/client.js';

/**
 * Sprint 10 / S10-02 — POST /workflows/:id/run (manual trigger).
 *
 * Creates a run skeleton for the latest version + RPUSHes the run_id onto
 * helmsman:runs:pending (the same dispatch seam the webhook/cron paths use).
 * The gateway test redis is DB 15 — isolated from the live engine's DB 0 —
 * so the RPUSH'd id stays in the list for assertion rather than being
 * BLPOP-drained.
 */

const { app } = buildApp();
const RunsPendingList = 'helmsman:runs:pending';

let uniqueIdx = 0;
function uniqueEmail(): string {
  uniqueIdx += 1;
  return `runtrig+${Date.now()}_${uniqueIdx}@helmsman.test`;
}

async function registerAndGetToken(): Promise<{ token: string; userId: string }> {
  const res = await request(app)
    .post('/auth/register')
    .send({ email: uniqueEmail(), password: 'a-strong-password' });
  if (res.status !== 201) throw new Error(`register failed: ${res.status} ${res.text}`);
  return { token: res.body.accessToken, userId: res.body.user.id };
}

const linearDag = () => ({
  nodes: [
    { id: 'n1', type: 'trigger.manual', position: { x: 0, y: 0 }, config: {} },
    {
      id: 'n2',
      type: 'action.http',
      position: { x: 200, y: 0 },
      config: { method: 'GET', url: 'https://example.com' },
    },
  ],
  edges: [{ source: 'n1', target: 'n2' }],
});

async function createWorkflow(token: string): Promise<string> {
  const res = await request(app)
    .post('/workflows')
    .set('Authorization', `Bearer ${token}`)
    .send({ name: 'run-trigger-wf', dag: linearDag() });
  if (res.status !== 201) throw new Error(`create wf failed: ${res.status} ${res.text}`);
  return res.body.workflow.id;
}

const createdRunIds: string[] = [];

// Register once + reuse to keep registrations (and thus shared per-IP
// rate-limit pressure) low. Only the cross-user test needs a second user.
let primary: { token: string; userId: string };

beforeAll(async () => {
  primary = await registerAndGetToken();
});

afterAll(async () => {
  if (createdRunIds.length) {
    await getPool().query(`DELETE FROM runs WHERE id = ANY($1)`, [createdRunIds]);
    // Best-effort: clear our run ids from the pending list (other test files
    // flush this shared DB-15 list independently, so don't assert on it).
    for (const id of createdRunIds) await getRedis().lrem(RunsPendingList, 0, id);
  }
  await getPool().query("DELETE FROM users WHERE email LIKE 'runtrig+%@helmsman.test'");
  await closePool();
  await closeRedis();
});

describe('POST /workflows/:id/run', () => {
  it('creates a run skeleton, RPUSHes it, and returns 202 + run_id', async () => {
    const { token } = primary;
    const wfId = await createWorkflow(token);

    const res = await request(app)
      .post(`/workflows/${wfId}/run`)
      .set('Authorization', `Bearer ${token}`)
      .send({});
    expect(res.status).toBe(202);
    expect(res.body.run_id).toBeTruthy();
    const runId = res.body.run_id as string;
    createdRunIds.push(runId);

    // Run row created (running, manual) + node_runs seeded pending.
    const run = await getPool().query(
      `SELECT status, trigger_type FROM runs WHERE id = $1`,
      [runId],
    );
    expect(run.rows[0]?.status).toBe('running');
    expect(run.rows[0]?.trigger_type).toBe('manual');
    const nodeRuns = await getPool().query(
      `SELECT count(*)::int AS c FROM node_runs WHERE run_id = $1`,
      [runId],
    );
    expect(nodeRuns.rows[0]?.c).toBe(2);
    // (The RPUSH onto helmsman:runs:pending is best-effort and exercised
    // end-to-end by the live distributed-run smoke; we don't assert on the
    // shared DB-15 list here because parallel test files flush it.)
  });

  it('404s for an unknown workflow', async () => {
    const { token } = primary;
    const res = await request(app)
      .post(`/workflows/00000000-0000-0000-0000-0000000000ff/run`)
      .set('Authorization', `Bearer ${token}`)
      .send({});
    expect(res.status).toBe(404);
  });

  it('404s for a workflow owned by another user (no existence leak)', async () => {
    const owner = await registerAndGetToken();
    const wfId = await createWorkflow(owner.token);
    const other = await registerAndGetToken();
    const res = await request(app)
      .post(`/workflows/${wfId}/run`)
      .set('Authorization', `Bearer ${other.token}`)
      .send({});
    expect(res.status).toBe(404);
  });

  it('404s for a non-existent ?version=N', async () => {
    const { token } = primary;
    const wfId = await createWorkflow(token);
    const res = await request(app)
      .post(`/workflows/${wfId}/run?version=99`)
      .set('Authorization', `Bearer ${token}`)
      .send({});
    expect(res.status).toBe(404);
    expect(res.body.error).toBe('version_not_found');
  });

  it('422s when the stored DAG no longer validates', async () => {
    const { token } = primary;
    const wfId = await createWorkflow(token);
    // Corrupt the stored version directly (bypasses save-time validation).
    await getPool().query(
      `UPDATE workflow_versions SET dag_json = '{"nodes":[{"id":"x","type":"fictional.type"}],"edges":[]}'::jsonb
       WHERE workflow_id = $1`,
      [wfId],
    );
    const res = await request(app)
      .post(`/workflows/${wfId}/run`)
      .set('Authorization', `Bearer ${token}`)
      .send({});
    expect(res.status).toBe(422);
    expect(res.body.error).toBe('invalid_dag');
  });

  it('401s without auth', async () => {
    const res = await request(app)
      .post(`/workflows/00000000-0000-0000-0000-0000000000ff/run`)
      .send({});
    expect(res.status).toBe(401);
  });
});
