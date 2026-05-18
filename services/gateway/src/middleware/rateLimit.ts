import type { NextFunction, Request, Response } from 'express';
import { loadConfig } from '../config.js';
import { getRedis } from '../redis/client.js';

const WINDOW_SECONDS = 60;

function clientKey(req: Request): string {
  // Trust X-Forwarded-For only if the app is behind a known proxy. For local
  // dev and Sprint-1 docker-compose there is no proxy, so req.ip is fine.
  // When deploying behind nginx-ingress in Sprint 12, set app.set('trust proxy', N).
  return req.ip ?? 'unknown';
}

export interface RateLimitInfo {
  limit: number;
  remaining: number;
  resetSeconds: number;
  allowed: boolean;
}

export async function checkRateLimit(key: string, limit: number): Promise<RateLimitInfo> {
  const redis = getRedis();
  const bucket = `rl:${key}:${Math.floor(Date.now() / 1000 / WINDOW_SECONDS)}`;
  // Pipeline INCR + EXPIRE — single round-trip; EXPIRE only sets on first hit
  // via NX (Redis 7+).
  const pipeline = redis.multi();
  pipeline.incr(bucket);
  pipeline.expire(bucket, WINDOW_SECONDS, 'NX');
  pipeline.ttl(bucket);
  const results = await pipeline.exec();
  if (!results) {
    return { limit, remaining: limit, resetSeconds: WINDOW_SECONDS, allowed: true };
  }
  const count = Number(results[0]?.[1] ?? 0);
  const ttl = Number(results[2]?.[1] ?? WINDOW_SECONDS);
  return {
    limit,
    remaining: Math.max(0, limit - count),
    resetSeconds: ttl > 0 ? ttl : WINDOW_SECONDS,
    allowed: count <= limit,
  };
}

export function rateLimitMiddleware(req: Request, res: Response, next: NextFunction): void {
  const config = loadConfig();
  const limit = config.RATE_LIMIT_PER_MIN;
  checkRateLimit(clientKey(req), limit)
    .then((info) => {
      res.setHeader('RateLimit-Limit', String(info.limit));
      res.setHeader('RateLimit-Remaining', String(info.remaining));
      res.setHeader('RateLimit-Reset', String(info.resetSeconds));
      if (!info.allowed) {
        res.setHeader('Retry-After', String(info.resetSeconds));
        res
          .status(429)
          .json({ error: 'rate_limited', message: 'Too many requests', retryAfter: info.resetSeconds });
        return;
      }
      next();
    })
    .catch((err) => {
      // If Redis is unreachable, fail open (log + allow). Health endpoint
      // will surface the outage; a partial outage shouldn't black-hole the API.
      req.log?.warn({ err }, 'rate limiter unavailable; allowing request');
      next();
    });
}
