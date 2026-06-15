import { maybeOne, query } from './query.js';

/**
 * Sprint 11 / S11-03 — credentials data layer.
 *
 * The `credentials` table (Sprint-1 schema) stores `encrypted_value bytea`
 * (AES-256-GCM, see credentials/crypto.ts). The plaintext value NEVER leaves
 * this layer except via getDecryptableCredentialForUser, which returns the raw
 * ciphertext for the caller to decrypt — list/detail endpoints use the
 * metadata-only shape.
 */

/** Metadata-only view — safe to return over the API (no ciphertext, no value). */
export interface CredentialMeta {
  id: string;
  name: string;
  type: string;
  created_at: Date;
}

export async function listCredentialsForUser(userId: string): Promise<CredentialMeta[]> {
  return query<CredentialMeta>(
    `SELECT id, name, type, created_at
       FROM credentials
      WHERE user_id = $1
      ORDER BY created_at DESC, name ASC`,
    [userId],
  );
}

export async function createCredential(params: {
  userId: string;
  name: string;
  type: string;
  encryptedValue: Buffer;
}): Promise<CredentialMeta> {
  const rows = await query<CredentialMeta>(
    `INSERT INTO credentials (user_id, name, type, encrypted_value)
     VALUES ($1, $2, $3, $4)
     RETURNING id, name, type, created_at`,
    [params.userId, params.name, params.type, params.encryptedValue],
  );
  return rows[0]!;
}

/** Delete a credential, user-scoped. Returns true when a row was removed. */
export async function deleteCredential(userId: string, id: string): Promise<boolean> {
  const rows = await query<{ id: string }>(
    `DELETE FROM credentials WHERE id = $1 AND user_id = $2 RETURNING id`,
    [id, userId],
  );
  return rows.length > 0;
}

/** Ciphertext-bearing row for the worker decrypt path (S11-04). User-scoped. */
export interface CredentialCipher {
  id: string;
  type: string;
  encrypted_value: Buffer;
}

export async function getCredentialCipherForUser(
  userId: string,
  id: string,
): Promise<CredentialCipher | undefined> {
  return maybeOne<CredentialCipher>(
    `SELECT id, type, encrypted_value
       FROM credentials
      WHERE id = $1 AND user_id = $2`,
    [id, userId],
  );
}
