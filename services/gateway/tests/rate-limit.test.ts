import './setup.js';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { parseConfig, setConfig } from '../src/config.js';
import { buildApp } from '../src/app.js';
import { closePool } from '../src/db/pool.js';
import { closeRedis, getRedis } from '../src/redis/client.js';

// Seed the memoized config with a tight rate limit (3 req/min) without
// mutating process.env. Per-request middleware reads via loadConfig() and
// gets the seeded value.
setConfig(parseConfig({ ...process.env, RATE_LIMIT_PER_MIN: '3' }));

const { app } = buildApp();

beforeAll(async () => {
  await getRedis().flushdb();
});

afterAll(async () => {
  await getRedis().flushdb();
  await closeRedis();
  await closePool();
  // Restore the default for any subsequent test files.
  setConfig(parseConfig(process.env));
});

describe('rate limiter (3 req/min/IP)', () => {
  it('allows up to the limit then 429s', async () => {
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
