import { Router } from 'express';
import { getPool } from '../db/pool.js';
import { getRedis } from '../redis/client.js';

export const healthRouter = Router();

async function checkPostgres(): Promise<'ok' | 'down'> {
  try {
    const result = await Promise.race([
      getPool().query('SELECT 1'),
      timeout(1_000, 'postgres-timeout'),
    ]);
    return result ? 'ok' : 'down';
  } catch {
    return 'down';
  }
}

async function checkRedis(): Promise<'ok' | 'down'> {
  try {
    const pong = await Promise.race([getRedis().ping(), timeout(1_000, 'redis-timeout')]);
    return pong === 'PONG' ? 'ok' : 'down';
  } catch {
    return 'down';
  }
}

function timeout<T = never>(ms: number, label: string): Promise<T> {
  return new Promise<T>((_resolve, reject) => {
    setTimeout(() => reject(new Error(label)), ms);
  });
}

healthRouter.get('/', async (_req, res) => {
  const [postgres, redis] = await Promise.all([checkPostgres(), checkRedis()]);
  const ok = postgres === 'ok' && redis === 'ok';
  res.status(ok ? 200 : 503).json({
    status: ok ? 'ok' : 'degraded',
    services: { postgres, redis },
  });
});
