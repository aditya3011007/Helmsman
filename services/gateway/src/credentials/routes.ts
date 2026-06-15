import { Router } from 'express';
import type { Request, Response } from 'express';
import { z } from 'zod';
import { requireAuth } from '../auth/middleware.js';
import {
  createCredential,
  deleteCredential,
  listCredentialsForUser,
} from '../db/credentials.js';
import { encryptSecret } from './crypto.js';

/**
 * Sprint 11 / S11-03 — credentials CRUD.
 *
 *   POST   /credentials        create (encrypts the value at rest)
 *   GET    /credentials        list — metadata ONLY (never the value)
 *   DELETE /credentials/:id    delete (user-scoped)
 *
 * The plaintext `value` is accepted on create, encrypted immediately, and
 * never returned by any endpoint. The worker decrypts at execution time
 * (S11-04) using the shared CREDENTIALS_ENCRYPTION_KEY.
 */
export const credentialsRouter = Router();

credentialsRouter.use(requireAuth);

const createSchema = z.object({
  name: z.string().min(1).max(200),
  type: z.string().min(1).max(64),
  value: z.string().min(1).max(8192),
});

const uuidSchema = z.string().uuid();

credentialsRouter.get('/', async (req: Request, res: Response) => {
  const creds = await listCredentialsForUser(req.user!.id);
  res.json({ credentials: creds });
});

credentialsRouter.post('/', async (req: Request, res: Response) => {
  const parsed = createSchema.safeParse(req.body);
  if (!parsed.success) {
    const fields: Record<string, string> = {};
    for (const i of parsed.error.issues) {
      const p = i.path.join('.');
      if (!(p in fields)) fields[p] = i.message;
    }
    return res.status(422).json({ error: 'validation_failed', fields });
  }

  let encrypted: Buffer;
  try {
    encrypted = encryptSecret(parsed.data.value);
  } catch (err) {
    req.log?.error({ err }, 'credential encryption failed');
    return res.status(500).json({ error: 'internal_error' });
  }

  try {
    const cred = await createCredential({
      userId: req.user!.id,
      name: parsed.data.name,
      type: parsed.data.type,
      encryptedValue: encrypted,
    });
    res.status(201).json({ credential: cred });
  } catch (err) {
    if (isPgError(err) && err.code === '23505') {
      return res.status(409).json({ error: 'name_taken', message: 'A credential with that name already exists' });
    }
    throw err;
  }
});

credentialsRouter.delete('/:id', async (req: Request, res: Response) => {
  const id = uuidSchema.safeParse(req.params.id);
  if (!id.success) return res.status(404).json({ error: 'not_found' });
  const deleted = await deleteCredential(req.user!.id, id.data);
  if (!deleted) return res.status(404).json({ error: 'not_found' });
  res.status(204).end();
});

interface PgError {
  code?: string;
}
function isPgError(e: unknown): e is PgError {
  return typeof e === 'object' && e !== null && 'code' in e;
}
