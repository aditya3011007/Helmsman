import './setup.js';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { closePool, getPool } from '../src/db/pool.js';
import { closeRedis } from '../src/redis/client.js';
import { decryptSecret, encryptSecret } from '../src/credentials/crypto.js';

/**
 * Sprint 11 / S11-03 — credentials encryption + CRUD.
 */

const { app } = buildApp();

let uniqueIdx = 0;
function uniqueEmail(): string {
  uniqueIdx += 1;
  return `cred+${Date.now()}_${uniqueIdx}@helmsman.test`;
}

let primary: { token: string; userId: string };

async function registerAndGetToken(): Promise<{ token: string; userId: string }> {
  const res = await request(app)
    .post('/auth/register')
    .send({ email: uniqueEmail(), password: 'a-strong-password' });
  if (res.status !== 201) throw new Error(`register failed: ${res.status} ${res.text}`);
  return { token: res.body.accessToken, userId: res.body.user.id };
}

beforeAll(async () => {
  primary = await registerAndGetToken();
});

afterAll(async () => {
  await getPool().query("DELETE FROM users WHERE email LIKE 'cred+%@helmsman.test'");
  await closePool();
  await closeRedis();
});

describe('credentials crypto (AES-256-GCM)', () => {
  it('round-trips encrypt → decrypt', () => {
    const blob = encryptSecret('s3cr3t-token');
    expect(Buffer.isBuffer(blob)).toBe(true);
    // The ciphertext does not contain the plaintext.
    expect(blob.toString('utf8')).not.toContain('s3cr3t-token');
    expect(decryptSecret(blob)).toBe('s3cr3t-token');
  });

  it('produces a different nonce/ciphertext each time (non-deterministic)', () => {
    const a = encryptSecret('same');
    const b = encryptSecret('same');
    expect(a.equals(b)).toBe(false);
    expect(decryptSecret(a)).toBe('same');
    expect(decryptSecret(b)).toBe('same');
  });

  it('detects tampering (GCM auth tag)', () => {
    const blob = encryptSecret('integrity');
    blob[blob.length - 1] ^= 0xff; // flip a tag byte
    expect(() => decryptSecret(blob)).toThrow();
  });
});

describe('credentials CRUD', () => {
  it('creates a credential and never returns the value', async () => {
    const res = await request(app)
      .post('/credentials')
      .set('Authorization', `Bearer ${primary.token}`)
      .send({ name: 'my-api-key', type: 'bearer', value: 'super-secret-value' });
    expect(res.status).toBe(201);
    expect(res.body.credential).toMatchObject({ name: 'my-api-key', type: 'bearer' });
    expect(JSON.stringify(res.body)).not.toContain('super-secret-value');
    expect(res.body.credential.value).toBeUndefined();
    expect(res.body.credential.encrypted_value).toBeUndefined();
  });

  it('stores the value encrypted at rest (decryptable, not plaintext)', async () => {
    await request(app)
      .post('/credentials')
      .set('Authorization', `Bearer ${primary.token}`)
      .send({ name: 'at-rest', type: 'bearer', value: 'plaintext-xyz' });
    const row = await getPool().query<{ encrypted_value: Buffer }>(
      `SELECT encrypted_value FROM credentials WHERE user_id = $1 AND name = 'at-rest'`,
      [primary.userId],
    );
    const blob = row.rows[0]!.encrypted_value;
    expect(blob.toString('utf8')).not.toContain('plaintext-xyz');
    expect(decryptSecret(blob)).toBe('plaintext-xyz');
  });

  it('lists credentials as metadata only (no value)', async () => {
    const res = await request(app)
      .get('/credentials')
      .set('Authorization', `Bearer ${primary.token}`);
    expect(res.status).toBe(200);
    expect(Array.isArray(res.body.credentials)).toBe(true);
    for (const c of res.body.credentials) {
      expect(c).toHaveProperty('id');
      expect(c).toHaveProperty('name');
      expect(c).toHaveProperty('type');
      expect(c.value).toBeUndefined();
      expect(c.encrypted_value).toBeUndefined();
    }
  });

  it('409s on a duplicate name', async () => {
    const body = { name: 'dupe', type: 'bearer', value: 'v1' };
    const first = await request(app)
      .post('/credentials')
      .set('Authorization', `Bearer ${primary.token}`)
      .send(body);
    expect(first.status).toBe(201);
    const second = await request(app)
      .post('/credentials')
      .set('Authorization', `Bearer ${primary.token}`)
      .send(body);
    expect(second.status).toBe(409);
  });

  it('422s on invalid input', async () => {
    const res = await request(app)
      .post('/credentials')
      .set('Authorization', `Bearer ${primary.token}`)
      .send({ name: '', type: 'bearer', value: 'x' });
    expect(res.status).toBe(422);
  });

  it('deletes a credential (user-scoped) and 404s cross-user', async () => {
    const created = await request(app)
      .post('/credentials')
      .set('Authorization', `Bearer ${primary.token}`)
      .send({ name: 'to-delete', type: 'bearer', value: 'v' });
    const id = created.body.credential.id;

    // Another user can't delete it.
    const other = await registerAndGetToken();
    const cross = await request(app)
      .delete(`/credentials/${id}`)
      .set('Authorization', `Bearer ${other.token}`);
    expect(cross.status).toBe(404);

    // Owner can.
    const del = await request(app)
      .delete(`/credentials/${id}`)
      .set('Authorization', `Bearer ${primary.token}`);
    expect(del.status).toBe(204);
  });

  it('401s without auth', async () => {
    const res = await request(app).get('/credentials');
    expect(res.status).toBe(401);
  });
});
