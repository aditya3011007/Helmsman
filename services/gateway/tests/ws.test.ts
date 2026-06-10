import './setup.js';
import request from 'supertest';
import type { AddressInfo } from 'node:net';
import { io as ioClient, type Socket as ClientSocket } from 'socket.io-client';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { buildApp } from '../src/app.js';
import { closePool, getPool } from '../src/db/pool.js';
import { closeRedis, getRedis } from '../src/redis/client.js';
import { ChannelRunEvents, subscribeRunEvents } from '../src/ws/subscriber.js';
import { consumeTicket, mintTicket } from '../src/ws/tickets.js';

/**
 * Sprint 10 / S10-01 — WebSocket transport backbone.
 *
 * Exercises the full live-view auth + fan-out path against the real
 * Socket.io server: ticket mint/consume (ADR-027), the /auth/ws-ticket
 * endpoint, handshake accept/reject, per-run room authorization +
 * snapshot, and the helmsman:run:events pub/sub → room fan-out (ADR-028).
 */

const { app, httpServer, io } = buildApp();
const runEvents = subscribeRunEvents(io);

let baseUrl: string;

beforeAll(async () => {
  await new Promise<void>((resolve) => httpServer.listen(0, resolve));
  const addr = httpServer.address() as AddressInfo;
  baseUrl = `http://localhost:${addr.port}`;
});

afterAll(async () => {
  await runEvents.close();
  await new Promise<void>((resolve) => httpServer.close(() => resolve()));
  await closePool();
  await closeRedis();
});

let uniqueIdx = 0;
function uniqueEmail(): string {
  uniqueIdx += 1;
  return `ws+${Date.now()}_${uniqueIdx}@helmsman.test`;
}

async function registerUser(): Promise<{ token: string; userId: string }> {
  const res = await request(app)
    .post('/auth/register')
    .send({ email: uniqueEmail(), password: 'a-strong-password' });
  if (res.status !== 201) throw new Error(`register failed: ${res.status} ${res.text}`);
  return { token: res.body.accessToken, userId: res.body.user.id };
}

async function seedRun(userId: string, status = 'running'): Promise<string> {
  const pool = getPool();
  const wf = await pool.query<{ id: string }>(
    `INSERT INTO workflows (user_id, name) VALUES ($1, 'ws-test-wf') RETURNING id`,
    [userId],
  );
  const wfId = wf.rows[0]!.id;
  const ver = await pool.query<{ id: string }>(
    `INSERT INTO workflow_versions (workflow_id, version, dag_json)
     VALUES ($1, 1, '{"nodes":[],"edges":[]}'::jsonb) RETURNING id`,
    [wfId],
  );
  const run = await pool.query<{ id: string }>(
    `INSERT INTO runs (workflow_id, version_id, status, trigger_type)
     VALUES ($1, $2, $3, 'manual') RETURNING id`,
    [wfId, ver.rows[0]!.id, status],
  );
  return run.rows[0]!.id;
}

async function getTicket(token: string): Promise<string> {
  const res = await request(app)
    .post('/auth/ws-ticket')
    .set('Authorization', `Bearer ${token}`);
  if (res.status !== 201) throw new Error(`ws-ticket failed: ${res.status} ${res.text}`);
  return res.body.ticket;
}

/** Open a client socket with the given ticket. Does not wait for connect. */
function openSocket(ticket: string): ClientSocket {
  return ioClient(baseUrl, {
    path: '/ws',
    transports: ['websocket'],
    auth: { ticket },
    reconnection: false,
    forceNew: true,
  });
}

function withTimeout<T>(p: Promise<T>, ms: number, label: string): Promise<T> {
  return Promise.race([
    p,
    new Promise<T>((_, reject) =>
      setTimeout(() => reject(new Error(`timeout: ${label}`)), ms),
    ),
  ]);
}

describe('WS tickets (ADR-027)', () => {
  it('mintTicket → consumeTicket resolves the user and is single-use', async () => {
    const t = await mintTicket('user-abc');
    expect(await consumeTicket(t)).toBe('user-abc');
    // Second consume: already deleted (single-use).
    expect(await consumeTicket(t)).toBeNull();
  });

  it('consumeTicket rejects malformed / unknown tickets', async () => {
    expect(await consumeTicket('does-not-exist')).toBeNull();
    expect(await consumeTicket('')).toBeNull();
    expect(await consumeTicket(undefined)).toBeNull();
  });

  it('POST /auth/ws-ticket requires auth', async () => {
    const res = await request(app).post('/auth/ws-ticket');
    expect(res.status).toBe(401);
  });

  it('POST /auth/ws-ticket returns a ticket for an authed user', async () => {
    const { token } = await registerUser();
    const res = await request(app)
      .post('/auth/ws-ticket')
      .set('Authorization', `Bearer ${token}`);
    expect(res.status).toBe(201);
    expect(typeof res.body.ticket).toBe('string');
    expect(res.body.expires_in).toBeGreaterThan(0);
  });
});

describe('WS handshake + rooms (ADR-027/028)', () => {
  it('rejects a handshake with an invalid ticket', async () => {
    const sock = openSocket('not-a-real-ticket');
    try {
      await withTimeout(
        new Promise<void>((resolve, reject) => {
          sock.on('connect', () => reject(new Error('unexpected connect')));
          sock.on('connect_error', () => resolve());
        }),
        5000,
        'connect_error',
      );
    } finally {
      sock.close();
    }
  });

  it('authed client subscribes to its own run and receives a snapshot', async () => {
    const { token, userId } = await registerUser();
    const runId = await seedRun(userId, 'running');
    const sock = openSocket(await getTicket(token));
    try {
      const snapshot = await withTimeout(
        new Promise<{ run: { id: string; status: string } }>((resolve, reject) => {
          sock.on('connect_error', reject);
          sock.on('connect', () => sock.emit('subscribe', { run_id: runId }));
          sock.on('run:snapshot', resolve);
          sock.on('subscribe:error', (e: unknown) =>
            reject(new Error(`subscribe:error ${JSON.stringify(e)}`)),
          );
        }),
        5000,
        'run:snapshot',
      );
      expect(snapshot.run.id).toBe(runId);
      expect(snapshot.run.status).toBe('running');
    } finally {
      sock.close();
    }
  });

  it('rejects subscribe to a run owned by another user (no existence leak)', async () => {
    const { token } = await registerUser(); // user A
    const { userId: otherId } = await registerUser(); // user B owns the run
    const otherRun = await seedRun(otherId, 'running');
    const sock = openSocket(await getTicket(token));
    try {
      const err = await withTimeout(
        new Promise<{ error: string }>((resolve, reject) => {
          sock.on('connect', () => sock.emit('subscribe', { run_id: otherRun }));
          sock.on('subscribe:error', resolve);
          sock.on('run:snapshot', () => reject(new Error('unexpected snapshot')));
        }),
        5000,
        'subscribe:error',
      );
      expect(err.error).toBe('not_found');
    } finally {
      sock.close();
    }
  });

  it('fans a published run event out to the subscribed run room', async () => {
    const { token, userId } = await registerUser();
    const runId = await seedRun(userId, 'running');
    const sock = openSocket(await getTicket(token));
    try {
      // Join the room first (wait for the snapshot to confirm membership).
      await withTimeout(
        new Promise<void>((resolve, reject) => {
          sock.on('connect_error', reject);
          sock.on('connect', () => sock.emit('subscribe', { run_id: runId }));
          sock.on('run:snapshot', () => resolve());
          sock.on('subscribe:error', (e: unknown) =>
            reject(new Error(`subscribe:error ${JSON.stringify(e)}`)),
          );
        }),
        5000,
        'join room',
      );

      const eventP = new Promise<{ run_id: string; node_id: string; status: string }>(
        (resolve) => sock.on('run:event', resolve),
      );

      // Simulate the engine publishing a node transition.
      await getRedis().publish(
        ChannelRunEvents,
        JSON.stringify({
          kind: 'node',
          run_id: runId,
          node_id: 'n1',
          node_type: 'action.http',
          status: 'running',
          attempt: 1,
        }),
      );

      const evt = await withTimeout(eventP, 5000, 'run:event');
      expect(evt.run_id).toBe(runId);
      expect(evt.node_id).toBe('n1');
      expect(evt.status).toBe('running');
    } finally {
      sock.close();
    }
  });
});
