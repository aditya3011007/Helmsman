import './setup.js';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { closePool, getPool } from '../src/db/pool.js';
import { closeRedis, getRedis } from '../src/redis/client.js';

/**
 * Sprint 7 / S07-04 — schedules CRUD + helmsman:schedules:changed
 * publish coverage.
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

async function seedWorkflow(userId: string): Promise<{ wfId: string }> {
  const pool = getPool();
  const wfRes = await pool.query<{ id: string }>(
    `INSERT INTO workflows (user_id, name) VALUES ($1, $2) RETURNING id`,
    [userId, 'schedules-test-wf'],
  );
  const wfId = wfRes.rows[0]!.id;
  await pool.query(
    `INSERT INTO workflow_versions (workflow_id, version, dag_json)
     VALUES ($1, 1, '{"nodes":[{"id":"n","type":"trigger.manual","position":{"x":0,"y":0},"config":{}}],"edges":[]}'::jsonb)`,
    [wfId],
  );
  return { wfId };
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

describe('schedules CRUD', () => {
  it('401 when creating without auth', async () => {
    const res = await request(app).post(
      '/workflows/00000000-0000-0000-0000-000000000000/schedules',
    );
    expect(res.status).toBe(401);
  });

  it('422 on invalid cron expression', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);
    const res = await request(app)
      .post(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ cron_expr: 'not a cron expr' });
    expect(res.status).toBe(422);
    expect(res.body.error).toBe('invalid_cron_expr');
  });

  it('404 against a workflow the user does not own', async () => {
    const owner = await registerAndGetToken();
    const intruder = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);
    const res = await request(app)
      .post(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${intruder.token}`)
      .send({ cron_expr: '*/5 * * * *' });
    expect(res.status).toBe(404);
  });

  it('201 creates + computes next_fire_at + defaults catchup_policy + publishes', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);

    // Subscribe BEFORE creating to catch the publish.
    const sub = getRedis().duplicate();
    const received: string[] = [];
    await new Promise<void>((resolve, reject) => {
      sub.subscribe('helmsman:schedules:changed', (err) => (err ? reject(err) : resolve()));
    });
    sub.on('message', (_ch, msg) => received.push(msg));
    await new Promise((r) => setTimeout(r, 50));

    const res = await request(app)
      .post(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ cron_expr: '*/5 * * * *' });
    expect(res.status).toBe(201);
    expect(res.body.schedule.cron_expr).toBe('*/5 * * * *');
    expect(res.body.schedule.enabled).toBe(true);
    expect(res.body.schedule.catchup_policy).toBe('skip_missed');
    expect(res.body.schedule.next_fire_at).toBeDefined();
    expect(new Date(res.body.schedule.next_fire_at).getTime()).toBeGreaterThan(Date.now() - 1000);

    // Wait for publish.
    const deadline = Date.now() + 1000;
    while (received.length === 0 && Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, 20));
    }
    await sub.quit();
    expect(received).toContain(res.body.schedule.id);
  });

  it('GET lists by workflow + scopes by owner', async () => {
    const owner = await registerAndGetToken();
    const intruder = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);

    await request(app)
      .post(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ cron_expr: '@hourly' });

    const ownerList = await request(app)
      .get(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(ownerList.status).toBe(200);
    expect(ownerList.body.schedules.length).toBeGreaterThan(0);

    const intruderList = await request(app)
      .get(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${intruder.token}`);
    expect(intruderList.status).toBe(200);
    expect(intruderList.body.schedules).toHaveLength(0);
  });

  it('PATCH disables; PATCH cron_expr recomputes next_fire_at', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);
    const created = await request(app)
      .post(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ cron_expr: '@hourly' });
    const id = created.body.schedule.id;
    const originalNext = new Date(created.body.schedule.next_fire_at).getTime();

    // Disable.
    const disableRes = await request(app)
      .patch(`/schedules/${id}`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ enabled: false });
    expect(disableRes.status).toBe(200);
    expect(disableRes.body.schedule.enabled).toBe(false);

    // Change cron_expr — next_fire_at must move.
    const cronChangeRes = await request(app)
      .patch(`/schedules/${id}`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ cron_expr: '*/1 * * * *' });
    expect(cronChangeRes.status).toBe(200);
    const newNext = new Date(cronChangeRes.body.schedule.next_fire_at).getTime();
    expect(newNext).not.toBe(originalNext);
  });

  it('PATCH 422 on invalid cron_expr does NOT mutate the row', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);
    const created = await request(app)
      .post(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ cron_expr: '@hourly' });
    const id = created.body.schedule.id;

    const res = await request(app)
      .patch(`/schedules/${id}`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ cron_expr: 'not valid' });
    expect(res.status).toBe(422);

    const after = await request(app)
      .get(`/schedules/${id}`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(after.body.schedule.cron_expr).toBe('@hourly');
  });

  it('intruder cannot read / patch / delete another user\'s schedule', async () => {
    const owner = await registerAndGetToken();
    const intruder = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);
    const created = await request(app)
      .post(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ cron_expr: '@hourly' });
    const id = created.body.schedule.id;

    const getRes = await request(app)
      .get(`/schedules/${id}`)
      .set('Authorization', `Bearer ${intruder.token}`);
    expect(getRes.status).toBe(404);

    const patchRes = await request(app)
      .patch(`/schedules/${id}`)
      .set('Authorization', `Bearer ${intruder.token}`)
      .send({ enabled: false });
    expect(patchRes.status).toBe(404);

    const delRes = await request(app)
      .delete(`/schedules/${id}`)
      .set('Authorization', `Bearer ${intruder.token}`);
    expect(delRes.status).toBe(404);
  });

  it('DELETE publishes the id on schedules:changed and removes the row', async () => {
    const owner = await registerAndGetToken();
    const { wfId } = await seedWorkflow(owner.userId);
    const created = await request(app)
      .post(`/workflows/${wfId}/schedules`)
      .set('Authorization', `Bearer ${owner.token}`)
      .send({ cron_expr: '@hourly' });
    const id = created.body.schedule.id;

    const sub = getRedis().duplicate();
    const received: string[] = [];
    await new Promise<void>((resolve, reject) => {
      sub.subscribe('helmsman:schedules:changed', (err) => (err ? reject(err) : resolve()));
    });
    sub.on('message', (_ch, msg) => received.push(msg));
    await new Promise((r) => setTimeout(r, 50));

    const delRes = await request(app)
      .delete(`/schedules/${id}`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(delRes.status).toBe(204);

    const deadline = Date.now() + 1000;
    while (received.length === 0 && Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, 20));
    }
    await sub.quit();
    expect(received).toContain(id);

    const getRes = await request(app)
      .get(`/schedules/${id}`)
      .set('Authorization', `Bearer ${owner.token}`);
    expect(getRes.status).toBe(404);
  });
});
