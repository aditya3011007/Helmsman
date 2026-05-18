import bcrypt from 'bcryptjs';
import {
  createUser,
  findUserByEmail,
  findUserById,
  PG_UNIQUE_VIOLATION,
  toPublicUser,
} from '../db/users.js';
import type { PublicUser } from '../db/users.js';
import {
  assertRefreshTokenActive,
  issueTokenPair,
  revokeRefreshToken,
  rotateRefreshToken,
  verifyRefreshToken,
} from './jwt.js';
import type { TokenPair } from './jwt.js';

const BCRYPT_COST = 10;

export class AuthError extends Error {
  constructor(
    public readonly code:
      | 'EMAIL_TAKEN'
      | 'INVALID_CREDENTIALS'
      | 'INVALID_REFRESH_TOKEN'
      | 'USER_NOT_FOUND',
    message: string,
  ) {
    super(message);
    this.name = 'AuthError';
  }
}

export interface RegistrationResult {
  user: PublicUser;
  tokens: TokenPair;
}

export async function registerUser(email: string, password: string): Promise<RegistrationResult> {
  const passwordHash = await bcrypt.hash(password, BCRYPT_COST);
  try {
    const row = await createUser(email, passwordHash);
    const tokens = await issueTokenPair(row.id, row.email);
    return { user: toPublicUser(row), tokens };
  } catch (err) {
    if (isPgError(err) && err.code === PG_UNIQUE_VIOLATION) {
      throw new AuthError('EMAIL_TAKEN', 'Email is already registered');
    }
    throw err;
  }
}

export interface LoginResult {
  user: PublicUser;
  tokens: TokenPair;
}

export async function loginUser(email: string, password: string): Promise<LoginResult> {
  const row = await findUserByEmail(email);
  if (!row) throw new AuthError('INVALID_CREDENTIALS', 'Invalid credentials');
  const ok = await bcrypt.compare(password, row.password_hash);
  if (!ok) throw new AuthError('INVALID_CREDENTIALS', 'Invalid credentials');
  const tokens = await issueTokenPair(row.id, row.email);
  return { user: toPublicUser(row), tokens };
}

export async function refreshSession(refreshToken: string): Promise<TokenPair> {
  let claims;
  try {
    claims = verifyRefreshToken(refreshToken);
  } catch {
    throw new AuthError('INVALID_REFRESH_TOKEN', 'Invalid refresh token');
  }
  try {
    await assertRefreshTokenActive(claims.jti, claims.sub);
  } catch {
    throw new AuthError('INVALID_REFRESH_TOKEN', 'Refresh token is no longer active');
  }
  const user = await findUserById(claims.sub);
  if (!user) throw new AuthError('USER_NOT_FOUND', 'User no longer exists');
  return rotateRefreshToken(claims.jti, user.id, user.email);
}

export async function logoutSession(refreshToken: string): Promise<void> {
  let claims;
  try {
    claims = verifyRefreshToken(refreshToken);
  } catch {
    // Logout of an invalid token is a no-op — don't leak whether it was real.
    return;
  }
  await revokeRefreshToken(claims.jti);
}

interface PgError {
  code?: string;
}

function isPgError(e: unknown): e is PgError {
  return typeof e === 'object' && e !== null && 'code' in e;
}
