import { maybeOne, one } from './query.js';

export interface UserRow {
  id: string;
  email: string;
  password_hash: string;
  created_at: Date;
}

export interface PublicUser {
  id: string;
  email: string;
  created_at: Date;
}

export function toPublicUser(row: UserRow): PublicUser {
  return { id: row.id, email: row.email, created_at: row.created_at };
}

/** Insert a new user. Caller must hash the password. Throws on duplicate email. */
export async function createUser(email: string, passwordHash: string): Promise<UserRow> {
  return one<UserRow>(
    `INSERT INTO users (email, password_hash)
     VALUES ($1, $2)
     RETURNING id, email, password_hash, created_at`,
    [email.toLowerCase(), passwordHash],
  );
}

export async function findUserByEmail(email: string): Promise<UserRow | undefined> {
  return maybeOne<UserRow>(
    `SELECT id, email, password_hash, created_at
     FROM users
     WHERE lower(email) = lower($1)`,
    [email],
  );
}

export async function findUserById(id: string): Promise<UserRow | undefined> {
  return maybeOne<UserRow>(
    `SELECT id, email, password_hash, created_at
     FROM users
     WHERE id = $1`,
    [id],
  );
}

/** PG duplicate-key SQLSTATE; surfaced from createUser via err.code on the pg error. */
export const PG_UNIQUE_VIOLATION = '23505';
