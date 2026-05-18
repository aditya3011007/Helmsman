import './setup.js';
import { describe, expect, it, beforeAll, afterAll } from 'vitest';
import {
  assertRefreshTokenActive,
  issueTokenPair,
  revokeRefreshToken,
  rotateRefreshToken,
  signAccessToken,
  verifyAccessToken,
  verifyRefreshToken,
} from '../src/auth/jwt.js';
import { closeRedis, getRedis } from '../src/redis/client.js';

beforeAll(async () => {
  await getRedis().flushdb();
});

afterAll(async () => {
  await getRedis().flushdb();
  await closeRedis();
});

describe('jwt', () => {
  it('signs and verifies an access token', () => {
    const token = signAccessToken('user-1', 'a@example.com');
    const claims = verifyAccessToken(token);
    expect(claims.sub).toBe('user-1');
    expect(claims.email).toBe('a@example.com');
    expect(claims.type).toBe('access');
  });

  it('rejects a refresh token used as access', async () => {
    const { refreshToken } = await issueTokenPair('user-2', 'b@example.com');
    expect(() => verifyAccessToken(refreshToken)).toThrow();
  });

  it('issues a refresh token and accepts it as active', async () => {
    const { refreshToken } = await issueTokenPair('user-3', 'c@example.com');
    const claims = verifyRefreshToken(refreshToken);
    expect(claims.type).toBe('refresh');
    await expect(assertRefreshTokenActive(claims.jti, 'user-3')).resolves.toBeUndefined();
  });

  it('rotation invalidates the previous refresh token', async () => {
    const initial = await issueTokenPair('user-4', 'd@example.com');
    const initialClaims = verifyRefreshToken(initial.refreshToken);

    const rotated = await rotateRefreshToken(initialClaims.jti, 'user-4', 'd@example.com');
    const rotatedClaims = verifyRefreshToken(rotated.refreshToken);

    await expect(assertRefreshTokenActive(initialClaims.jti, 'user-4')).rejects.toThrow();
    await expect(assertRefreshTokenActive(rotatedClaims.jti, 'user-4')).resolves.toBeUndefined();
  });

  it('revocation blocks even a non-expired refresh token', async () => {
    const { refreshToken } = await issueTokenPair('user-5', 'e@example.com');
    const claims = verifyRefreshToken(refreshToken);
    await revokeRefreshToken(claims.jti);
    await expect(assertRefreshTokenActive(claims.jti, 'user-5')).rejects.toThrow();
  });
});
