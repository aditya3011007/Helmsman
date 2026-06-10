import { loadConfig } from './config.js';
import { buildApp } from './app.js';
import { logger } from './logger.js';
import { closePool } from './db/pool.js';
import { closeRedis } from './redis/client.js';
import { subscribeRunEvents } from './ws/subscriber.js';

async function main(): Promise<void> {
  const config = loadConfig();
  const { httpServer, io } = buildApp();

  // Sprint 10 / ADR-028: bridge the engine's helmsman:run:events pub/sub to
  // Socket.io rooms. One subscriber per process; closed on shutdown.
  const runEvents = subscribeRunEvents(io);

  httpServer.listen(config.GATEWAY_PORT, () => {
    logger.info({ port: config.GATEWAY_PORT, env: config.NODE_ENV }, 'gateway listening');
  });

  const shutdown = async (signal: string): Promise<void> => {
    logger.info({ signal }, 'shutting down');
    httpServer.close(() => logger.info('http server closed'));
    await Promise.allSettled([runEvents.close(), closePool(), closeRedis()]);
    process.exit(0);
  };

  process.on('SIGINT', () => void shutdown('SIGINT'));
  process.on('SIGTERM', () => void shutdown('SIGTERM'));
}

main().catch((err) => {
  // eslint-disable-next-line no-console
  console.error('fatal startup error', err);
  process.exit(1);
});
