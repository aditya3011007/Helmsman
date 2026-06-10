import { Router } from 'express';
import type { Request, Response } from 'express';
import type { z } from 'zod';
import { loginBodySchema, refreshBodySchema, registerBodySchema } from './schemas.js';
import { AuthError, loginUser, logoutSession, refreshSession, registerUser } from './service.js';
import { requireAuth } from './middleware.js';
import { mintTicket, TICKET_TTL_SECONDS } from '../ws/tickets.js';

export const authRouter = Router();

// Sprint 10 / ADR-027 — mint a single-use WebSocket ticket for the
// authenticated user. The Next BFF calls this (cookie → bearer); the
// browser uses the returned ticket in the Socket.io handshake.
authRouter.post('/ws-ticket', requireAuth, async (req: Request, res: Response) => {
  try {
    const ticket = await mintTicket(req.user!.id);
    res.status(201).json({ ticket, expires_in: TICKET_TTL_SECONDS });
  } catch (err) {
    req.log?.error({ err }, 'ws-ticket mint failed');
    res.status(500).json({ error: 'internal_error' });
  }
});

authRouter.post('/register', async (req, res) => {
  const parsed = registerBodySchema.safeParse(req.body);
  if (!parsed.success) return sendValidationError(res, parsed.error);
  try {
    const { user, tokens } = await registerUser(parsed.data.email, parsed.data.password);
    res.status(201).json({ user, ...tokens });
  } catch (err) {
    handleAuthError(req, res, err);
  }
});

authRouter.post('/login', async (req, res) => {
  const parsed = loginBodySchema.safeParse(req.body);
  if (!parsed.success) return sendValidationError(res, parsed.error);
  try {
    const { user, tokens } = await loginUser(parsed.data.email, parsed.data.password);
    res.status(200).json({ user, ...tokens });
  } catch (err) {
    handleAuthError(req, res, err);
  }
});

authRouter.post('/refresh', async (req, res) => {
  const parsed = refreshBodySchema.safeParse(req.body);
  if (!parsed.success) return sendValidationError(res, parsed.error);
  try {
    const tokens = await refreshSession(parsed.data.refreshToken);
    res.status(200).json(tokens);
  } catch (err) {
    handleAuthError(req, res, err);
  }
});

authRouter.post('/logout', async (req, res) => {
  const parsed = refreshBodySchema.safeParse(req.body);
  if (!parsed.success) return sendValidationError(res, parsed.error);
  await logoutSession(parsed.data.refreshToken);
  res.status(204).end();
});

function sendValidationError(res: Response, err: z.ZodError): void {
  const fields: Record<string, string> = {};
  for (const issue of err.issues) {
    const path = issue.path.join('.');
    if (!(path in fields)) fields[path] = issue.message;
  }
  res.status(422).json({ error: 'validation_failed', fields });
}

function handleAuthError(req: Request, res: Response, err: unknown): void {
  if (err instanceof AuthError) {
    switch (err.code) {
      case 'EMAIL_TAKEN':
        res.status(409).json({ error: 'email_taken', message: err.message });
        return;
      case 'INVALID_CREDENTIALS':
        res.status(401).json({ error: 'invalid_credentials', message: err.message });
        return;
      case 'INVALID_REFRESH_TOKEN':
        res.status(401).json({ error: 'invalid_refresh_token', message: err.message });
        return;
      case 'USER_NOT_FOUND':
        res.status(401).json({ error: 'invalid_refresh_token', message: err.message });
        return;
    }
  }
  req.log?.error({ err }, 'unexpected auth error');
  res.status(500).json({ error: 'internal_error' });
}
