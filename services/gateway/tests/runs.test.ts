import './setup.js';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { closePool, getPool } from '../src/db/pool.js';
import { closeRedis, getRedis } from '../src/redis/client.js';

/**
 * Sprint 6 / S06-06 — POST /runs/:id/cancel.
 *
 * Most of these tests seed a run row directly via SQL because the
 * gateway doesn't yet have a "create run" endpoint (that lands in
 * Sprint 10's S10-02). The behaviours we care about for S06-06 are
 * orthogonal: auth + scoping + state machine + redis publish, all of
 * which are testable against an arbitrary seeded run.
 */

const { app } = buildApp();

let uniqueIdx = 0;
function uniqueEmail(): string {
  uniqueIdx += 1;
  return `test+${Date.now()}_${uniqueIdx}@helmsman.test`;
}

async function registerAndGetToken(): Promise<{ token: string; userId: string }> {
  const email = uniqueEmail();
  const res = await request(app)
    .post('/auth/register')
    .send({ email, password: 'a-strong-password' });
  if (res.status !== 201) throw new Error(`register failed: ${res.status} ${res.text}`);
  return { token: res.body.accessToken, userId: res.body.user.id };
}

/**
 * Seed: user already exists; build a workflow + version + run row
 * with the supplied status. Returns the run id.
 */
async function seedRun(userId: string, status: string): Promise<string> {
  const pool = getPool();
  const wfRes = await pool.query<{ id: string }>(
    `INSERT INTO workflows (user_id, name) VALUES ($1, $2) RETURNING id`,
    [userId, 'runs-test-wf'],
  );
  const wfId = wfRes.rows[0]!.id;
  const verRes = await pool.query<{ id: string }>(
    `INSERT INTO workflow_versions (workflow_id, version, dag_json)
     VALUES ($1, 1, '{"nodes":[],"edges":[]}'::jsonb) RETURNING id`,
    [wfId],
  );
  const verId = verRes.rows[0]!.id;
  const runRes = await pool.query<{ id: string }>(
    `INSERT INTO runs (workflow_id, version_id, status, trigger_type)
     VALUES ($1, $2, $3, 'manual') RETURNING id`,
    [wfId, verId, status],
  );
  return runRes.rows[0]!.id;
}

beforeAll(async () => {
  await getRedis().flushdb();
  await getPool().query("DELETE FROM users WHERE email LIKE 'test+%@helmsman.test'");
});

afterAll(async () => {
  await getPool().query("DELETE FROM users WHERE email LIKE 'test+%@helmsman.test'");
  await getRedis().flushdb();
  await closeRedis();
  await closePool();
});

describe('POST /runs/:id/cancel', () => {
  it('rejects requests without auth', async () => {
    const res = await request(app).post('/runs/00000000-0000-0000-0000-000000000000/cancel');
    expect(res.status).toBe(401);
  });

  it('400 on a non-uuid path', async () => {
    const { token } = await registerAndGetToken();
    const res = await request(app)
      .post('/runs/not-a-uuid/cancel')
      .set('Authorization', `Bearer ${token}`);
    expect(res.status).toBe(400);
    expect(res.body.error).toBe('invalid_run_id');
  });

  it('404 when the run does not exist', async () => {
    const { token } = await registerAndGetToken();
    const res = await request(app)
      .post('/runs/11111111-1111-1111-1111-111111111111/cancel')
      .set('Authorization', `Bearer ${token}`);
    expect(res.status).toBe(404);
    expect(res.body.error).toBe('run_not_found');
  });

  it('404 when the run belongs to a different user (no enumeration leak)', async () => {
    const owner = await registerAndGetToken();
    const intruder = await registerAndGetToken();
    const runId = await seedRun(owner.userId, 'running');

    const res = await request(app)
      .post(`/runs/${runId}/cancel`)
      .set('Authorization', `Bearer ${intruder.token}`);
    expect(res.status).toBe(404);
    expect(res.body.error).toBe('run_not_found');
  });

  it('409 when the run is already in a terminal status', async () => {
    const owner = await registerAndGetToken();
    const runId = await seedRun(owner.userId, 'success');

    const res = await request(app)
      .post(`/runs/${runId}/cancel`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(res.status).toBe(409);
    expect(res.body.error).toBe('run_not_cancellable');
    expect(res.body.status).toBe('success');
  });

  it('200 + transitions running → cancelling + publishes on the channel', async () => {
    const owner = await registerAndGetToken();
    const runId = await seedRun(owner.userId, 'running');

    // Subscribe BEFORE the request so we don't miss the publish.
    const sub = getRedis().duplicate();
    const received: string[] = [];
    await new Promise<void>((resolve, reject) => {
      sub.subscribe('helmsman:run:cancel', (err) => (err ? reject(err) : resolve()));
    });
    sub.on('message', (_channel, msg) => {
      received.push(msg);
    });
    // Small delay to make sure the SUBSCRIBE has been processed by
    // the redis server before we PUBLISH.
    await new Promise((r) => setTimeout(r, 50));

    const res = await request(app)
      .post(`/runs/${runId}/cancel`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(res.status).toBe(200);
    expect(res.body).toMatchObject({ run_id: runId, status: 'cancelling' });

    // Wait for the publish to land.
    const deadline = Date.now() + 1000;
    while (received.length === 0 && Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, 20));
    }
    await sub.quit();
    expect(received).toEqual([runId]);

    // Postgres row should now read 'cancelling'.
    const row = await getPool().query<{ status: string }>(
      `SELECT status FROM runs WHERE id = $1`,
      [runId],
    );
    expect(row.rows[0]?.status).toBe('cancelling');
  });

  it('409 when the run is already in cancelling (race with peer)', async () => {
    const owner = await registerAndGetToken();
    const runId = await seedRun(owner.userId, 'cancelling');

    const res = await request(app)
      .post(`/runs/${runId}/cancel`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(res.status).toBe(409);
    expect(res.body.error).toBe('run_not_cancellable');
  });
});
