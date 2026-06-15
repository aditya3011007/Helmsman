import { createCipheriv, createDecipheriv, randomBytes } from 'node:crypto';
import { loadConfig } from '../config.js';

/**
 * Sprint 11 / ADR-030 — credentials encryption at rest.
 *
 * AES-256-GCM. The key is a base64 of exactly 32 bytes from
 * CREDENTIALS_ENCRYPTION_KEY. The stored blob is `nonce(12) || ciphertext ||
 * tag(16)` — GCM's auth tag makes tampering detectable on decrypt (a modified
 * blob throws). Plaintext is only ever held transiently in memory at
 * encrypt/decrypt time; it is never logged, returned by an API, or written to
 * node_runs (see the worker's redaction, S11-04).
 */

const NONCE_BYTES = 12;
const TAG_BYTES = 16;
const KEY_BYTES = 32;

let cachedKey: Buffer | undefined;

/** Resolve + validate the 32-byte key once. Throws (fail-fast) on a bad key. */
function key(): Buffer {
  if (cachedKey) return cachedKey;
  const raw = Buffer.from(loadConfig().CREDENTIALS_ENCRYPTION_KEY, 'base64');
  if (raw.length !== KEY_BYTES) {
    throw new Error(
      `CREDENTIALS_ENCRYPTION_KEY must decode to ${KEY_BYTES} bytes, got ${raw.length}`,
    );
  }
  cachedKey = raw;
  return cachedKey;
}

/** Encrypt plaintext → `nonce || ciphertext || tag` buffer for the bytea column. */
export function encryptSecret(plaintext: string): Buffer {
  const nonce = randomBytes(NONCE_BYTES);
  const cipher = createCipheriv('aes-256-gcm', key(), nonce);
  const ciphertext = Buffer.concat([cipher.update(plaintext, 'utf8'), cipher.final()]);
  const tag = cipher.getAuthTag();
  return Buffer.concat([nonce, ciphertext, tag]);
}

/** Decrypt a `nonce || ciphertext || tag` buffer. Throws if tampered/short. */
export function decryptSecret(blob: Buffer): string {
  if (blob.length < NONCE_BYTES + TAG_BYTES) {
    throw new Error('credentials: ciphertext blob too short');
  }
  const nonce = blob.subarray(0, NONCE_BYTES);
  const tag = blob.subarray(blob.length - TAG_BYTES);
  const ciphertext = blob.subarray(NONCE_BYTES, blob.length - TAG_BYTES);
  const decipher = createDecipheriv('aes-256-gcm', key(), nonce);
  decipher.setAuthTag(tag);
  return Buffer.concat([decipher.update(ciphertext), decipher.final()]).toString('utf8');
}

/** Test-only: clear the memoized key (e.g. after changing the env in a test). */
export function _resetKeyForTests(): void {
  cachedKey = undefined;
}
