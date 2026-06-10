import type { Server, Socket } from 'socket.io';
import { z } from 'zod';
import { logger } from '../logger.js';
import { consumeTicket } from './tickets.js';
import { getNodeRunsForRun, getRunForUser } from '../db/runs.js';

/**
 * Sprint 10 / ADR-028 — live-execution Socket.io handlers.
 *
 * Transport: the browser opens a Socket.io connection to the gateway at
 * `path: '/ws'` (the public BFF surface — never browser→engine). The
 * handshake is authed by a single-use ticket (ADR-027). A connected client
 * `subscribe`s to a run room; the gateway authorizes ownership, replays a
 * snapshot of the current persisted state, then streams live deltas that
 * the run-events subscriber fans into the room (see subscriber.ts).
 */

interface RunSocketData {
  userId: string;
}

const subscribeSchema = z.object({ run_id: z.string().uuid() });

/** The Socket.io room name for a run's live events. */
export function roomFor(runId: string): string {
  return `run:${runId}`;
}

/**
 * Attach the handshake-auth middleware + connection handlers to `io`.
 * Replaces the Sprint-2 no-op connection handler.
 */
export function setupRunSockets(io: Server): void {
  // Handshake auth: resolve the single-use ticket → userId, or reject the
  // connection. socket.io surfaces the rejection to the client as a
  // `connect_error`.
  io.use((socket, next) => {
    const ticket = (socket.handshake.auth as { ticket?: unknown } | undefined)?.ticket;
    void consumeTicket(ticket)
      .then((userId) => {
        if (!userId) {
          next(new Error('unauthorized'));
          return;
        }
        (socket.data as RunSocketData).userId = userId;
        next();
      })
      .catch((err: unknown) => {
        logger.warn({ err }, 'ws handshake: ticket consume failed');
        next(new Error('unauthorized'));
      });
  });

  io.on('connection', (socket: Socket) => {
    const { userId } = socket.data as RunSocketData;
    logger.debug({ socketId: socket.id, userId }, 'ws client connected');

    socket.on('subscribe', (payload: unknown) => {
      void handleSubscribe(socket, userId, payload);
    });

    socket.on('unsubscribe', (payload: unknown) => {
      const parsed = subscribeSchema.safeParse(payload);
      if (parsed.success) void socket.leave(roomFor(parsed.data.run_id));
    });
  });
}

async function handleSubscribe(socket: Socket, userId: string, payload: unknown): Promise<void> {
  const parsed = subscribeSchema.safeParse(payload);
  if (!parsed.success) {
    socket.emit('subscribe:error', { error: 'invalid_run_id' });
    return;
  }
  const runId = parsed.data.run_id;

  try {
    // Authorization: the socket's user must own the run. A miss (unknown OR
    // cross-user) yields the same response — no existence leak, mirroring
    // the HTTP run routes.
    const run = await getRunForUser(userId, runId);
    if (!run) {
      socket.emit('subscribe:error', { run_id: runId, error: 'not_found' });
      return;
    }

    await socket.join(roomFor(runId));

    // Snapshot-then-stream: replay the current persisted state so a client
    // that connects mid-flight (or after the run finished) sees the full
    // picture before any live delta arrives. Same shape as GET /runs/:id.
    const nodeRuns = await getNodeRunsForRun(run.id);
    socket.emit('run:snapshot', {
      run: {
        id: run.id,
        workflow_id: run.workflow_id,
        status: run.status,
        trigger_type: run.trigger_type,
        started_at: run.started_at,
        finished_at: run.finished_at,
        error: run.error,
      },
      node_runs: nodeRuns.map((n) => ({
        id: n.id,
        node_id: n.node_id,
        node_type: n.node_type,
        status: n.status,
        attempt: n.attempt,
        started_at: n.started_at,
        finished_at: n.finished_at,
        error: n.error,
        error_class: n.error_class,
      })),
    });
  } catch (err) {
    logger.error({ err, runId }, 'ws subscribe failed');
    socket.emit('subscribe:error', { run_id: runId, error: 'internal_error' });
  }
}
