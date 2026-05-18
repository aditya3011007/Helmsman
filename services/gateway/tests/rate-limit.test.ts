import './setup.js';
// We override the limit BEFORE app construction so the config picks it up.
process.env.RATE_LIMIT_PER_MIN = '3';

import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { _resetConfigForTests } from '../src/config.js';
import { buildApp } from '../src/app.js';
import { closePool } from '../src/db/pool.js';
import { closeRedis, getRedis } from '../src/redis/client.js';

_resetConfigForTests();
const { app } = buildApp();

beforeAll(async () => {
  await getRedis().flushdb();
});

afterAll(async () => {
  await getRedis().flushdb();
  await closeRedis();
  await closePool();
  // Restore the default for any subsequent test files (vitest single-fork).
  process.env.RATE_LIMIT_PER_MIN = '100';
  _resetConfigForTests();
});

describe('rate limiter (3 req/min/IP)', () => {
  it('allows up to the limit then 429s', async () => {
    // /auth/login is the cheapest rate-limited route to hit; we don't care about
    // the login outcome here, only the response status flowing through the limiter.
    const res1 = await request(app).post('/auth/login').send({ email: 'x@y.z', password: 'x' });
    const res2 = await request(app).post('/auth/login').send({ email: 'x@y.z', password: 'x' });
    const res3 = await request(app).post('/auth/login').send({ email: 'x@y.z', password: 'x' });
    const res4 = await request(app).post('/auth/login').send({ email: 'x@y.z', password: 'x' });

    expect([res1.status, res2.status, res3.status].every((s) => s !== 429)).toBe(true);
    expect(res4.status).toBe(429);
    expect(res4.body.error).toBe('rate_limited');
    expect(res4.headers['retry-after']).toBeDefined();
    expect(res4.headers['ratelimit-limit']).toBe('3');
  });

  it('does NOT rate-limit /health', async () => {
    for (let i = 0; i < 10; i += 1) {
      const res = await request(app).get('/health');
      expect(res.status).toBe(200);
    }
  });
});
