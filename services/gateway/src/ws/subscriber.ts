import type { Server } from 'socket.io';
import { getRedis } from '../redis/client.js';
import { logger } from '../logger.js';
import { roomFor } from './socket.js';

/**
 * Sprint 10 / ADR-028 — the single gateway-side subscriber that bridges the
 * engine's Redis pub/sub event bus to Socket.io rooms.
 *
 * The worker + dispatcher PUBLISH node/run state transitions on
 * helmsman:run:events (see services/internal/events). This subscriber
 * receives each envelope and re-emits it into the Socket.io room for its
 * run_id, so every browser watching that run gets the live delta.
 *
 * One subscriber per gateway process. Best-effort: a malformed payload is
 * logged + dropped (never crashes the loop), mirroring the worker's
 * run-cancel subscriber.
 */

// MUST match events.ChannelRunEvents on the Go side.
export const ChannelRunEvents = 'helmsman:run:events';

export interface RunEventSubscription {
  /** Tear down the dedicated subscriber connection. */
  close: () => Promise<void>;
}

interface RunEventEnvelope {
  kind?: string;
  run_id?: string;
}

/**
 * Start the run-events subscriber and wire it to fan out into `io` rooms.
 * Returns a handle whose close() releases the dedicated connection.
 */
export function subscribeRunEvents(io: Server): RunEventSubscription {
  // An ioredis connection in subscriber mode can't issue normal commands,
  // so we duplicate the shared client rather than reuse it.
  const sub = getRedis().duplicate({ connectionName: 'helmsman-gateway-runevents' });

  sub.on('error', (err) => {
    logger.warn({ err }, 'run-events subscriber redis error');
  });

  sub.subscribe(ChannelRunEvents).catch((err: unknown) => {
    logger.error({ err }, 'run-events subscribe failed');
  });

  sub.on('message', (_channel: string, message: string) => {
    let evt: RunEventEnvelope;
    try {
      evt = JSON.parse(message) as RunEventEnvelope;
    } catch (err) {
      logger.warn({ err }, 'run-events: malformed payload dropped');
      return;
    }
    if (!evt || typeof evt.run_id !== 'string') {
      logger.warn({ message }, 'run-events: payload missing run_id; dropped');
      return;
    }
    io.to(roomFor(evt.run_id)).emit('run:event', evt);
  });

  logger.info({ channel: ChannelRunEvents }, 'run-events subscriber ready');

  return {
    close: async () => {
      await sub.quit().catch(() => {
        /* already disconnected */
      });
    },
  };
}
