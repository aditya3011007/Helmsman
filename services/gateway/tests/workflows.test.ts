import './setup.js';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { closePool, getPool } from '../src/db/pool.js';
import { closeRedis, getRedis } from '../src/redis/client.js';

const { app } = buildApp();

let uniqueIdx = 0;
function uniqueEmail(): string {
  uniqueIdx += 1;
  return `test+${Date.now()}_${uniqueIdx}@helmsman.test`;
}

/** Register a test user, return the access token + user id. */
async function registerAndGetToken(): Promise<{ token: string; userId: string; email: string }> {
  const email = uniqueEmail();
  const res = await request(app)
    .post('/auth/register')
    .send({ email, password: 'a-strong-password' });
  if (res.status !== 201) throw new Error(`register failed: ${res.status} ${res.text}`);
  return { token: res.body.accessToken, userId: res.body.user.id, email };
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

const cyclicDag = () => ({
  nodes: [
    { id: 'n1', type: 'trigger.manual', position: { x: 0, y: 0 }, config: {} },
    {
      id: 'n2',
      type: 'action.http',
      position: { x: 200, y: 0 },
      config: { method: 'GET', url: 'https://example.com' },
    },
  ],
  edges: [
    { source: 'n1', target: 'n2' },
    { source: 'n2', target: 'n1' },
  ],
});

beforeAll(async () => {
  await getRedis().flushdb();
  // Clean any test-user data + their owned workflows (CASCADE deletes versions).
  await getPool().query("DELETE FROM users WHERE email LIKE 'test+%@helmsman.test'");
});

afterAll(async () => {
  await getPool().query("DELETE FROM users WHERE email LIKE 'test+%@helmsman.test'");
  await getRedis().flushdb();
  await closeRedis();
  await closePool();
});

describe('POST /workflows', () => {
  it('creates a workflow + v1 with a valid linear DAG', async () => {
    const { token } = await registerAndGetToken();
    const res = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${token}`)
      .send({ name: 'My first workflow', dag: linearDag() });
    expect(res.status).toBe(201);
    expect(res.body.workflow).toHaveProperty('id');
    expect(res.body.workflow.name).toBe('My first workflow');
    expect(res.body.version.version).toBe(1);
  });

  it('rejects a cyclic DAG with 422 + offending node ids', async () => {
    const { token } = await registerAndGetToken();
    const res = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${token}`)
      .send({ name: 'looper', dag: cyclicDag() });
    expect(res.status).toBe(422);
    expect(res.body.error).toBe('invalid_dag');
    const cycleErr = res.body.errors.find((e: { code: string }) => e.code === 'CYCLE');
    expect(cycleErr).toBeDefined();
    expect(new Set(cycleErr.nodes)).toEqual(new Set(['n1', 'n2']));
  });

  it('rejects an unknown node type with 422', async () => {
    const { token } = await registerAndGetToken();
    const res = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${token}`)
      .send({
        name: 'bad',
        dag: {
          nodes: [{ id: 'n1', type: 'fictional.type', position: { x: 0, y: 0 }, config: {} }],
          edges: [],
        },
      });
    expect(res.status).toBe(422);
    expect(res.body.errors.some((e: { code: string }) => e.code === 'UNKNOWN_NODE_TYPE')).toBe(
      true,
    );
  });

  it('rejects a dangling edge with 422', async () => {
    const { token } = await registerAndGetToken();
    const res = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${token}`)
      .send({
        name: 'bad',
        dag: {
          nodes: [{ id: 'n1', type: 'trigger.manual', position: { x: 0, y: 0 }, config: {} }],
          edges: [{ source: 'n1', target: 'ghost' }],
        },
      });
    expect(res.status).toBe(422);
    expect(res.body.errors.some((e: { code: string }) => e.code === 'DANGLING_EDGE')).toBe(true);
  });

  it('rejects a malformed template with 422', async () => {
    const { token } = await registerAndGetToken();
    const res = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${token}`)
      .send({
        name: 'bad',
        dag: {
          nodes: [
            { id: 'n1', type: 'trigger.manual', position: { x: 0, y: 0 }, config: {} },
            {
              id: 'n2',
              type: 'action.http',
              position: { x: 0, y: 0 },
              config: { method: 'GET', url: 'http://x/{{nope}}' },
            },
          ],
          edges: [{ source: 'n1', target: 'n2' }],
        },
      });
    expect(res.status).toBe(422);
    expect(res.body.errors.some((e: { code: string }) => e.code === 'BAD_TEMPLATE')).toBe(true);
  });

  it('rejects without auth with 401', async () => {
    const res = await request(app).post('/workflows').send({ name: 'x', dag: linearDag() });
    expect(res.status).toBe(401);
  });
});

describe('GET /workflows (list)', () => {
  it('lists only the authed user’s workflows', async () => {
    const a = await registerAndGetToken();
    const b = await registerAndGetToken();
    await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${a.token}`)
      .send({ name: 'A1', dag: linearDag() });
    await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${a.token}`)
      .send({ name: 'A2', dag: linearDag() });
    await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${b.token}`)
      .send({ name: 'B1', dag: linearDag() });

    const listA = await request(app).get('/workflows').set('Authorization', `Bearer ${a.token}`);
    expect(listA.status).toBe(200);
    const namesA = listA.body.workflows.map((w: { name: string }) => w.name);
    expect(namesA).toContain('A1');
    expect(namesA).toContain('A2');
    expect(namesA).not.toContain('B1');

    const listB = await request(app).get('/workflows').set('Authorization', `Bearer ${b.token}`);
    expect(listB.body.workflows.every((w: { name: string }) => w.name === 'B1')).toBe(true);
  });

  it('returns current_version=1 for newly created workflows', async () => {
    const { token } = await registerAndGetToken();
    await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${token}`)
      .send({ name: 'fresh', dag: linearDag() });
    const list = await request(app).get('/workflows').set('Authorization', `Bearer ${token}`);
    expect(list.body.workflows[0].current_version).toBe(1);
  });
});

describe('GET /workflows/:id', () => {
  it('returns the latest version with dag_json embedded', async () => {
    const { token } = await registerAndGetToken();
    const created = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${token}`)
      .send({ name: 'one', dag: linearDag() });
    const id = created.body.workflow.id;

    const res = await request(app).get(`/workflows/${id}`).set('Authorization', `Bearer ${token}`);
    expect(res.status).toBe(200);
    expect(res.body.workflow.id).toBe(id);
    expect(res.body.version.version).toBe(1);
    expect(res.body.version.dag_json.nodes).toHaveLength(2);
  });

  it('returns 404 when another user tries to read it', async () => {
    const a = await registerAndGetToken();
    const b = await registerAndGetToken();
    const created = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${a.token}`)
      .send({ name: 'mine', dag: linearDag() });
    const id = created.body.workflow.id;
    const res = await request(app).get(`/workflows/${id}`).set('Authorization', `Bearer ${b.token}`);
    expect(res.status).toBe(404);
  });

  it('returns 404 for a non-UUID id', async () => {
    const { token } = await registerAndGetToken();
    const res = await request(app)
      .get('/workflows/not-a-uuid')
      .set('Authorization', `Bearer ${token}`);
    expect(res.status).toBe(404);
  });

  it('can read the Sprint-1 seeded demo workflow when authed as the demo user', async () => {
    const login = await request(app)
      .post('/auth/login')
      .send({ email: 'demo@helmsman.local', password: 'helmsman-demo-dev-only' });
    const token = login.body.accessToken;
    const res = await request(app)
      .get('/workflows/00000000-0000-0000-0000-0000000000a0')
      .set('Authorization', `Bearer ${token}`);
    expect(res.status).toBe(200);
    expect(res.body.version.dag_json.nodes[0].type).toBe('trigger.manual');
    expect(res.body.version.dag_json.nodes[1].type).toBe('action.http');
  });
});

describe('PUT /workflows/:id (versioning)', () => {
  it('creates v2 instead of overwriting v1', async () => {
    const { token } = await registerAndGetToken();
    const created = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${token}`)
      .send({ name: 'evolves', dag: linearDag() });
    const id = created.body.workflow.id;

    const v2Body = {
      name: 'evolves v2',
      dag: {
        nodes: [
          ...linearDag().nodes,
          {
            id: 'n3',
            type: 'action.transform',
            position: { x: 400, y: 0 },
            config: { mapping: { out: '{{n2.body}}' } },
          },
        ],
        edges: [...linearDag().edges, { source: 'n2', target: 'n3' }],
      },
    };
    const put = await request(app)
      .put(`/workflows/${id}`)
      .set('Authorization', `Bearer ${token}`)
      .send(v2Body);
    expect(put.status).toBe(200);
    expect(put.body.version.version).toBe(2);

    const list = await request(app)
      .get(`/workflows/${id}/versions`)
      .set('Authorization', `Bearer ${token}`);
    expect(list.body.versions.map((v: { version: number }) => v.version).sort()).toEqual([1, 2]);

    const v1 = await request(app)
      .get(`/workflows/${id}/versions/1`)
      .set('Authorization', `Bearer ${token}`);
    expect(v1.body.version.dag_json.nodes).toHaveLength(2); // v1 unchanged

    const v2 = await request(app)
      .get(`/workflows/${id}/versions/2`)
      .set('Authorization', `Bearer ${token}`);
    expect(v2.body.version.dag_json.nodes).toHaveLength(3);

    const detail = await request(app).get(`/workflows/${id}`).set('Authorization', `Bearer ${token}`);
    expect(detail.body.workflow.name).toBe('evolves v2');
  });

  it('PUT 404s on a workflow owned by another user', async () => {
    const a = await registerAndGetToken();
    const b = await registerAndGetToken();
    const created = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${a.token}`)
      .send({ name: 'mine', dag: linearDag() });
    const id = created.body.workflow.id;
    const put = await request(app)
      .put(`/workflows/${id}`)
      .set('Authorization', `Bearer ${b.token}`)
      .send({ dag: linearDag() });
    expect(put.status).toBe(404);
  });
});

describe('DELETE /workflows/:id', () => {
  it('deletes a workflow with 204', async () => {
    const { token } = await registerAndGetToken();
    const created = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${token}`)
      .send({ name: 'doomed', dag: linearDag() });
    const id = created.body.workflow.id;

    const del = await request(app)
      .delete(`/workflows/${id}`)
      .set('Authorization', `Bearer ${token}`);
    expect(del.status).toBe(204);

    const after = await request(app)
      .get(`/workflows/${id}`)
      .set('Authorization', `Bearer ${token}`);
    expect(after.status).toBe(404);
  });

  it('DELETE 404s on another user’s workflow', async () => {
    const a = await registerAndGetToken();
    const b = await registerAndGetToken();
    const created = await request(app)
      .post('/workflows')
      .set('Authorization', `Bearer ${a.token}`)
      .send({ name: 'mine', dag: linearDag() });
    const del = await request(app)
      .delete(`/workflows/${created.body.workflow.id}`)
      .set('Authorization', `Bearer ${b.token}`);
    expect(del.status).toBe(404);
  });
});
