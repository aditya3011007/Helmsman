import './setup.js';
import request from 'supertest';
import { afterAll, describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { closePool } from '../src/db/pool.js';
import { closeRedis } from '../src/redis/client.js';

const { app } = buildApp();

afterAll(async () => {
  await closeRedis();
  await closePool();
});

describe('GET /health', () => {
  it('reports ok when postgres and redis are reachable', async () => {
    const res = await request(app).get('/health');
    expect(res.status).toBe(200);
    expect(res.body.status).toBe('ok');
    expect(res.body.services.postgres).toBe('ok');
    expect(res.body.services.redis).toBe('ok');
  });
});

describe('GET /metrics', () => {
  it('exposes prometheus metrics', async () => {
    const res = await request(app).get('/metrics');
    expect(res.status).toBe(200);
    expect(res.headers['content-type']).toContain('text/plain');
    expect(res.text).toContain('process_cpu_user_seconds_total');
    expect(res.text).toContain('service="helmsman-gateway"');
  });
});
