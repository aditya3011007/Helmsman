import { Redis } from 'ioredis';
import { loadConfig } from '../config.js';

let client: Redis | undefined;

export function getRedis(): Redis {
  if (client) return client;
  const config = loadConfig();
  client = new Redis(config.REDIS_URL, {
    maxRetriesPerRequest: 3,
    enableReadyCheck: true,
    lazyConnect: false,
    connectionName: 'helmsman-gateway',
  });
  // ioredis emits 'error' on transient failures; let pino-http log them via the app's error handler.
  // We intentionally don't crash the process on transient redis errors.
  client.on('error', () => {
    /* swallow — health check will reflect the outage */
  });
  return client;
}

export async function closeRedis(): Promise<void> {
  if (client) {
    await client.quit().catch(() => {
      /* ignore — already disconnected */
    });
    client = undefined;
  }
}
