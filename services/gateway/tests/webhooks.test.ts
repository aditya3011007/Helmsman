import './setup.js';
import request from 'supertest';
import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { closePool, getPool } from '../src/db/pool.js';
import { closeRedis, getRedis } from '../src/redis/client.js';

/**
 * Sprint 7 / S07-01 — webhook CRUD + public POST /hooks/:token.
 *
 * Coverage matrix:
 *   • owner-scoped CRUD: create, list, get, patch (enable/disable),
 *     delete — happy path + 401 + 404 (not-owned) + 422 (bad body)
 *   • public trigger: unknown token, disabled webhook, valid token
 *     with body — assert run skeleton lands in Postgres with
 *     trigger_payload populated; assert RPUSH to helmsman:runs:pending
 *   • per-token rate limit bucket distinct from global IP bucket
 *   • header blocklist removes cookie / authorization from trigger_payload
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
 * Seed a workflow + v1 with a simple 2-node DAG. The DAG is the
 * minimum the validator accepts (trigger.webhook → action.transform)
 * and is shaped so the trigger_payload references work in Sprint 7
 * S07-02. Returns the workflow id + version id.
 */
async function seedWorkflow(userId: string): Promise<{ wfId: string; versionId: string }> {
  const pool = getPool();
  const wfRes = await pool.query<{ id: string }>(
    `INSERT INTO workflows (user_id, name) VALUES ($1, $2) RETURNING id`,
    [userId, 'webhooks-test-wf'],
  );
  const wfId = wfRes.rows[0]!.id;
  const dag = {
    nodes: [
      { id: 'trigger', type: 'trigger.webhook', position: { x: 0, y: 0 }, config: {} },
      {
        id: 'noop',
        type: 'action.transform',
        position: { x: 100, y: 0 },
        config: { mapping: { echoed: '{{trigger.body}}' } },
      },
    ],
    edges: [{ source: 'trigger', target: 'noop' }],
  };
  const verRes = await pool.query<{ id: string }>(
    `INSERT INTO workflow_versions (workflow_id, version, dag_json)
     VALUES ($1, 1, $2::jsonb) RETURNING id`,
    [wfId, JSON.stringify(dag)],
  );
  return { wfId, versionId: verRes.rows[0]!.id };
}

beforeAll(async () => {
  await getRedis().flushdb();
  await getPool().query("DELETE FROM users WHERE email LIKE 'test+%@helmsman.test'");
});

beforeEach(async () => {
  // Clean the queue between tests so RPUSH assertions are deterministic.
  await getRedis().del('helmsman:runs:pending');
});

afterAll(async () => {
  await getPool().query("DELETE FROM users WHERE email LIKE 'test+%@helmsman.test'");
  await getRedis().flushdb();
  await closeRedis();
  await closePool();
});

// ─── owner-scoped CRUD ─────────────────────────────────────────────────────

describe('webhook CRUD (owner-scoped)', () => {
  it('401 when creating without auth', async () => {
    const res = await request(app).post(
      '/workflows/00000000-0000-0000-0000-000000000000/webhooks',
    );
    expect(res.status).toBe(401);
  });

  it('404 when creating against a workflow the user does not own', async () => {
    const owner = await registerAndGetToken();
    const intruder = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);

    const res = await request(app)
      .post(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${intruder.token}`);
    expect(res.status).toBe(404);
  });

  it('404 when the wfId path param is not a uuid', async () => {
    const owner = await registerAndGetToken();
    const res = await request(app)
      .post(`/workflows/not-a-uuid/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(res.status).toBe(404);
  });

  it('201 creates a webhook + returns path_token', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);

    const res = await request(app)
      .post(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(res.status).toBe(201);
    expect(res.body.webhook.workflow_id).toBe(wfId);
    expect(res.body.webhook.enabled).toBe(true);
    expect(res.body.webhook.path_token).toMatch(/^[A-Za-z0-9_-]{32}$/);
    expect(res.body.webhook.last_triggered_at).toBeNull();
  });

  it('GET lists the webhook + scopes by owner', async () => {
    const owner = await registerAndGetToken();
    const intruder = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);

    await request(app)
      .post(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);

    const ownerList = await request(app)
      .get(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(ownerList.status).toBe(200);
    expect(ownerList.body.webhooks).toHaveLength(1);

    // Intruder sees an empty list (not owned → no rows match).
    const intruderList = await request(app)
      .get(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${intruder.token}`);
    expect(intruderList.status).toBe(200);
    expect(intruderList.body.webhooks).toHaveLength(0);
  });

  it('PATCH disables; GET reflects; DELETE removes', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);

    const createRes = await request(app)
      .post(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);
    const webhookId = createRes.body.webhook.id;

    const patchRes = await request(app)
      .patch(`/webhooks/${webhookId}`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ enabled: false });
    expect(patchRes.status).toBe(200);
    expect(patchRes.body.webhook.enabled).toBe(false);

    const getRes = await request(app)
      .get(`/webhooks/${webhookId}`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(getRes.status).toBe(200);
    expect(getRes.body.webhook.enabled).toBe(false);

    const delRes = await request(app)
      .delete(`/webhooks/${webhookId}`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(delRes.status).toBe(204);

    const getAfter = await request(app)
      .get(`/webhooks/${webhookId}`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(getAfter.status).toBe(404);
  });

  it('intruder cannot delete or PATCH another user\'s webhook', async () => {
    const owner = await registerAndGetToken();
    const intruder = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);

    const createRes = await request(app)
      .post(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);
    const webhookId = createRes.body.webhook.id;

    const delRes = await request(app)
      .delete(`/webhooks/${webhookId}`)
      .set('Authorization', `Bearer ${intruder.token}`);
    expect(delRes.status).toBe(404);

    const patchRes = await request(app)
      .patch(`/webhooks/${webhookId}`)
      .set('Authorization', `Bearer ${intruder.token}`)
      .send({ enabled: false });
    expect(patchRes.status).toBe(404);
  });

  it('PATCH 422 when body is not {enabled:boolean}', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);
    const createRes = await request(app)
      .post(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);
    const webhookId = createRes.body.webhook.id;

    const patchRes = await request(app)
      .patch(`/webhooks/${webhookId}`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ enabled: 'yes' });
    expect(patchRes.status).toBe(422);
  });
});

// ─── public trigger ────────────────────────────────────────────────────────

describe('POST /hooks/:token (public)', () => {
  it('404 for a token that does not match the shape regex', async () => {
    const res = await request(app).post('/hooks/!!bad!!');
    expect(res.status).toBe(404);
  });

  it('404 for an unknown but well-shaped token (no enumeration leak)', async () => {
    const res = await request(app).post('/hooks/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa');
    expect(res.status).toBe(404);
  });

  it('404 for a disabled webhook (uniform with unknown)', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);
    const createRes = await request(app)
      .post(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);
    const { path_token, id: webhookId } = createRes.body.webhook;

    await request(app)
      .patch(`/webhooks/${webhookId}`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ enabled: false });

    const res = await request(app).post(`/hooks/${path_token}`).send({ ping: 'pong' });
    expect(res.status).toBe(404);
  });

  it('202 creates a run skeleton with trigger_payload + RPUSHes the id', async () => {
    const owner = await registerAndGetToken();
    const { wfId, versionId } = await seedWorkflow(owner.userId);
    const createRes = await request(app)
      .post(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);
    const { path_token } = createRes.body.webhook;

    const res = await request(app)
      .post(`/hooks/${path_token}`)
      .set('X-Custom-Header', 'visible')
      .set('Cookie', 'must-not-leak=secret')
      .set('Authorization', 'Bearer must-not-leak')
      .send({ foo: 'bar' });

    expect(res.status).toBe(202);
    expect(res.body.run_id).toMatch(/^[0-9a-f-]{36}$/);
    expect(res.body.accepted_at).toBeDefined();

    // Run skeleton in Postgres.
    const runRes = await getPool().query<{
      status: string;
      trigger_type: string;
      trigger_payload: unknown;
      workflow_id: string;
      version_id: string;
    }>(
      `SELECT status, trigger_type, trigger_payload, workflow_id, version_id
         FROM runs WHERE id = $1`,
      [res.body.run_id],
    );
    expect(runRes.rows[0]).toMatchObject({
      status: 'running',
      trigger_type: 'webhook',
      workflow_id: wfId,
      version_id: versionId,
    });
    const payload = runRes.rows[0]!.trigger_payload as {
      body: { foo: string };
      headers: Record<string, unknown>;
      query: Record<string, unknown>;
    };
    expect(payload.body).toEqual({ foo: 'bar' });
    expect(payload.headers).toHaveProperty('x-custom-header', 'visible');
    expect(payload.headers).not.toHaveProperty('cookie');
    expect(payload.headers).not.toHaveProperty('authorization');

    // node_runs skeleton.
    const nrRes = await getPool().query<{ node_id: string; status: string; attempt: number }>(
      `SELECT node_id, status, attempt FROM node_runs WHERE run_id = $1 ORDER BY node_id`,
      [res.body.run_id],
    );
    expect(nrRes.rows).toEqual([
      { node_id: 'noop', status: 'pending', attempt: 1 },
      { node_id: 'trigger', status: 'pending', attempt: 1 },
    ]);

    // RPUSH happened — list contains exactly this run_id.
    const queued = await getRedis().lrange('helmsman:runs:pending', 0, -1);
    expect(queued).toEqual([res.body.run_id]);

    // last_triggered_at bumped (best-effort, but the test waits long
    // enough that the async catch fires).
    await new Promise((r) => setTimeout(r, 50));
    const wh = await getPool().query<{ last_triggered_at: Date | null }>(
      `SELECT last_triggered_at FROM webhooks WHERE path_token = $1`,
      [path_token],
    );
    expect(wh.rows[0]!.last_triggered_at).not.toBeNull();
  });

  it('429 when the per-token rate limit is exhausted', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);
    const createRes = await request(app)
      .post(`/workflows/${wfId}/webhooks`)
      .set('Authorization', `Bearer ${owner.token}`);
    const { path_token } = createRes.body.webhook;

    // Pre-fill the per-token bucket above the 60/min ceiling. The
    // bucket key shape mirrors the rate limiter's internal format.
    const windowSec = 60;
    const bucketKey = `rl:hook:${path_token}:${Math.floor(Date.now() / 1000 / windowSec)}`;
    await getRedis().set(bucketKey, '61', 'EX', windowSec);

    const res = await request(app).post(`/hooks/${path_token}`).send({});
    expect(res.status).toBe(429);
    expect(res.body.error).toBe('rate_limited');
    expect(res.headers['retry-after']).toBeDefined();
  });
});
