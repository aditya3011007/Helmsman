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

describe('POST /auth/register', () => {
  it('creates a new user and returns tokens', async () => {
    const email = uniqueEmail();
    const res = await request(app)
      .post('/auth/register')
      .send({ email, password: 'a-strong-password' });
    expect(res.status).toBe(201);
    expect(res.body.user.email).toBe(email);
    expect(res.body.user).toHaveProperty('id');
    expect(typeof res.body.accessToken).toBe('string');
    expect(typeof res.body.refreshToken).toBe('string');
  });

  it('rejects duplicates with 409', async () => {
    const email = uniqueEmail();
    await request(app).post('/auth/register').send({ email, password: 'a-strong-password' });
    const res = await request(app)
      .post('/auth/register')
      .send({ email, password: 'a-strong-password' });
    expect(res.status).toBe(409);
    expect(res.body.error).toBe('email_taken');
  });

  it('rejects short password with 422', async () => {
    const res = await request(app)
      .post('/auth/register')
      .send({ email: uniqueEmail(), password: 'short' });
    expect(res.status).toBe(422);
    expect(res.body.error).toBe('validation_failed');
    expect(res.body.fields).toHaveProperty('password');
  });

  it('rejects bad email with 422', async () => {
    const res = await request(app)
      .post('/auth/register')
      .send({ email: 'not-an-email', password: 'a-strong-password' });
    expect(res.status).toBe(422);
    expect(res.body.fields).toHaveProperty('email');
  });
});

describe('POST /auth/login', () => {
  it('logs the seeded demo user in (validates pgcrypto $2a$ hash)', async () => {
    const res = await request(app)
      .post('/auth/login')
      .send({ email: 'demo@helmsman.local', password: 'helmsman-demo-dev-only' });
    expect(res.status).toBe(200);
    expect(res.body.user.email).toBe('demo@helmsman.local');
    expect(typeof res.body.accessToken).toBe('string');
    expect(typeof res.body.refreshToken).toBe('string');
  });

  it('rejects wrong password with 401', async () => {
    const res = await request(app)
      .post('/auth/login')
      .send({ email: 'demo@helmsman.local', password: 'wrong-password' });
    expect(res.status).toBe(401);
    expect(res.body.error).toBe('invalid_credentials');
  });

  it('rejects unknown email with 401 (does not leak existence)', async () => {
    const res = await request(app)
      .post('/auth/login')
      .send({ email: 'nobody@helmsman.test', password: 'a-strong-password' });
    expect(res.status).toBe(401);
    expect(res.body.error).toBe('invalid_credentials');
  });
});

describe('POST /auth/refresh', () => {
  it('rotates: new tokens issued, old refresh token rejected on reuse', async () => {
    const email = uniqueEmail();
    const reg = await request(app)
      .post('/auth/register')
      .send({ email, password: 'a-strong-password' });
    const original = reg.body.refreshToken as string;

    const rotated = await request(app).post('/auth/refresh').send({ refreshToken: original });
    expect(rotated.status).toBe(200);
    expect(typeof rotated.body.accessToken).toBe('string');
    expect(typeof rotated.body.refreshToken).toBe('string');
    expect(rotated.body.refreshToken).not.toBe(original);

    // Replaying the original refresh token must now fail.
    const replay = await request(app).post('/auth/refresh').send({ refreshToken: original });
    expect(replay.status).toBe(401);
    expect(replay.body.error).toBe('invalid_refresh_token');
  });

  it('rejects malformed refresh token with 401', async () => {
    const res = await request(app)
      .post('/auth/refresh')
      .send({ refreshToken: 'not.a.real.token' });
    expect(res.status).toBe(401);
  });
});

describe('GET /users/me', () => {
  it('returns the authed user', async () => {
    const email = uniqueEmail();
    const reg = await request(app)
      .post('/auth/register')
      .send({ email, password: 'a-strong-password' });
    const token = reg.body.accessToken as string;

    const me = await request(app).get('/users/me').set('Authorization', `Bearer ${token}`);
    expect(me.status).toBe(200);
    expect(me.body.user.email).toBe(email);
  });

  it('rejects missing token with 401', async () => {
    const res = await request(app).get('/users/me');
    expect(res.status).toBe(401);
  });

  it('rejects garbage token with 401', async () => {
    const res = await request(app).get('/users/me').set('Authorization', 'Bearer bogus');
    expect(res.status).toBe(401);
  });
});

describe('POST /auth/logout', () => {
  it('revokes the refresh token; subsequent refresh fails', async () => {
    const email = uniqueEmail();
    const reg = await request(app)
      .post('/auth/register')
      .send({ email, password: 'a-strong-password' });
    const refreshToken = reg.body.refreshToken as string;

    const logout = await request(app).post('/auth/logout').send({ refreshToken });
    expect(logout.status).toBe(204);

    const after = await request(app).post('/auth/refresh').send({ refreshToken });
    expect(after.status).toBe(401);
  });
});

describe('trace id header', () => {
  it('echoes a caller-supplied trace id', async () => {
    const res = await request(app).get('/health').set('x-trace-id', '01abcXYZ123');
    expect(res.headers['x-trace-id']).toBe('01abcXYZ123');
  });

  it('generates a trace id when none is provided', async () => {
    const res = await request(app).get('/health');
    expect(res.headers['x-trace-id']).toMatch(/^[A-Za-z0-9_-]+$/);
  });
});
