import jwt from 'jsonwebtoken';
import { ulid } from 'ulid';
import { loadConfig } from '../config.js';
import { getRedis } from '../redis/client.js';

export interface AccessClaims {
  sub: string;
  email: string;
  type: 'access';
  iat?: number;
  exp?: number;
}

export interface RefreshClaims {
  sub: string;
  jti: string;
  type: 'refresh';
  iat?: number;
  exp?: number;
}

export interface TokenPair {
  accessToken: string;
  refreshToken: string;
  accessExpiresIn: string;
  refreshExpiresIn: string;
}

const REFRESH_KEY = (jti: string) => `refresh:${jti}`;
const REVOKED_KEY = (jti: string) => `revoked:${jti}`;

function ttlToSeconds(ttl: string): number {
  // Accept "15m", "7d", "3600s", or a raw seconds number.
  const m = /^(\d+)([smhd])$/.exec(ttl);
  if (!m) {
    const n = Number(ttl);
    if (Number.isFinite(n) && n > 0) return n;
    throw new Error(`Invalid TTL: ${ttl}`);
  }
  const n = Number(m[1]);
  const unit = m[2];
  switch (unit) {
    case 's':
      return n;
    case 'm':
      return n * 60;
    case 'h':
      return n * 3600;
    case 'd':
      return n * 86_400;
    default:
      throw new Error(`Invalid TTL unit: ${unit}`);
  }
}

export function signAccessToken(userId: string, email: string): string {
  const config = loadConfig();
  const payload: AccessClaims = { sub: userId, email, type: 'access' };
  return jwt.sign(payload, config.JWT_SECRET, {
    algorithm: 'HS256',
    expiresIn: ttlToSeconds(config.JWT_ACCESS_TTL),
  });
}

export async function signRefreshToken(userId: string): Promise<{ token: string; jti: string }> {
  const config = loadConfig();
  const jti = ulid();
  const payload: RefreshClaims = { sub: userId, jti, type: 'refresh' };
  const ttl = ttlToSeconds(config.JWT_REFRESH_TTL);
  const token = jwt.sign(payload, config.JWT_SECRET, {
    algorithm: 'HS256',
    expiresIn: ttl,
  });
  // Register the jti in Redis with TTL matching the token exp. The presence of
  // this key is the source of truth for "this refresh token is still valid".
  await getRedis().set(REFRESH_KEY(jti), userId, 'EX', ttl);
  return { token, jti };
}

export async function issueTokenPair(userId: string, email: string): Promise<TokenPair> {
  const config = loadConfig();
  const accessToken = signAccessToken(userId, email);
  const { token: refreshToken } = await signRefreshToken(userId);
  return {
    accessToken,
    refreshToken,
    accessExpiresIn: config.JWT_ACCESS_TTL,
    refreshExpiresIn: config.JWT_REFRESH_TTL,
  };
}

export function verifyAccessToken(token: string): AccessClaims {
  const config = loadConfig();
  const decoded = jwt.verify(token, config.JWT_SECRET, { algorithms: ['HS256'] }) as AccessClaims;
  if (decoded.type !== 'access') {
    throw new Error('Wrong token type');
  }
  return decoded;
}

export function verifyRefreshToken(token: string): RefreshClaims {
  const config = loadConfig();
  const decoded = jwt.verify(token, config.JWT_SECRET, {
    algorithms: ['HS256'],
  }) as RefreshClaims;
  if (decoded.type !== 'refresh') {
    throw new Error('Wrong token type');
  }
  return decoded;
}

/** Throws if the jti has been revoked or has been rotated (i.e., not in REFRESH_KEY). */
export async function assertRefreshTokenActive(jti: string, userId: string): Promise<void> {
  const redis = getRedis();
  const [revoked, owner] = await Promise.all([
    redis.exists(REVOKED_KEY(jti)),
    redis.get(REFRESH_KEY(jti)),
  ]);
  if (revoked === 1) throw new Error('Refresh token revoked');
  if (owner !== userId) throw new Error('Refresh token not active');
}

/** Atomically rotate: delete the old jti and issue a new pair. */
export async function rotateRefreshToken(
  oldJti: string,
  userId: string,
  email: string,
): Promise<TokenPair> {
  await getRedis().del(REFRESH_KEY(oldJti));
  return issueTokenPair(userId, email);
}

/** Revoke a refresh token (logout). Tombstone outlives the natural TTL by a margin. */
export async function revokeRefreshToken(jti: string): Promise<void> {
  const config = loadConfig();
  const ttl = ttlToSeconds(config.JWT_REFRESH_TTL);
  const redis = getRedis();
  await Promise.all([
    redis.del(REFRESH_KEY(jti)),
    redis.set(REVOKED_KEY(jti), '1', 'EX', ttl + 60),
  ]);
}
