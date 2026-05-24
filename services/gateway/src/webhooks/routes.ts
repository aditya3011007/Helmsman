import { Router } from 'express';
import { z } from 'zod';
import { requireAuth } from '../auth/middleware.js';
import {
  createWebhook,
  deleteWebhook,
  getWebhookForUser,
  listWebhooksForWorkflow,
  setWebhookEnabled,
} from '../db/webhooks.js';

/**
 * Sprint 7 / S07-01 — owner-scoped webhook management.
 *
 *   POST   /workflows/:wfId/webhooks       create a webhook for a workflow
 *   GET    /workflows/:wfId/webhooks       list webhooks for a workflow
 *   GET    /webhooks/:id                   read one (owner-scoped)
 *   PATCH  /webhooks/:id  {enabled:bool}   enable / disable
 *   DELETE /webhooks/:id                   delete
 *
 * The public trigger surface is at POST /hooks/:token (a separate
 * router — see src/hooks/routes.ts — to keep auth + rate-limit policy
 * separate from this owner-scoped CRUD).
 */
export const webhooksRouter = Router();
webhooksRouter.use(requireAuth);

const uuidSchema = z.string().uuid();
const enabledBodySchema = z.object({ enabled: z.boolean() });

webhooksRouter.get('/:id', async (req, res) => {
  const idCheck = uuidSchema.safeParse(req.params.id);
  if (!idCheck.success) return res.status(404).json({ error: 'not_found' });

  const webhook = await getWebhookForUser(req.user!.id, idCheck.data);
  if (!webhook) return res.status(404).json({ error: 'not_found' });

  res.json({ webhook: serialize(webhook) });
});

webhooksRouter.patch('/:id', async (req, res) => {
  const idCheck = uuidSchema.safeParse(req.params.id);
  if (!idCheck.success) return res.status(404).json({ error: 'not_found' });

  const bodyCheck = enabledBodySchema.safeParse(req.body);
  if (!bodyCheck.success) {
    return res.status(422).json({ error: 'validation_failed', fields: { enabled: 'must be boolean' } });
  }

  const updated = await setWebhookEnabled(req.user!.id, idCheck.data, bodyCheck.data.enabled);
  if (!updated) return res.status(404).json({ error: 'not_found' });

  res.json({ webhook: serialize(updated) });
});

webhooksRouter.delete('/:id', async (req, res) => {
  const idCheck = uuidSchema.safeParse(req.params.id);
  if (!idCheck.success) return res.status(404).json({ error: 'not_found' });

  const deleted = await deleteWebhook(req.user!.id, idCheck.data);
  if (!deleted) return res.status(404).json({ error: 'not_found' });
  res.status(204).end();
});

/**
 * Workflow-scoped sub-router. Mounted at /workflows/:wfId/webhooks so
 * the wfId param is available on every handler via req.params.wfId.
 * Express needs `mergeParams: true` to inherit the parent's params;
 * the installed @types/express version doesn't expose the Router
 * generic, so we read req.params as a Record and re-validate.
 */
export const workflowWebhooksRouter = Router({ mergeParams: true });
workflowWebhooksRouter.use(requireAuth);

function wfIdFromParams(params: unknown): string | null {
  if (typeof params !== 'object' || params === null) return null;
  const raw = (params as Record<string, unknown>).wfId;
  if (typeof raw !== 'string') return null;
  return uuidSchema.safeParse(raw).success ? raw : null;
}

workflowWebhooksRouter.post('/', async (req, res) => {
  const wfId = wfIdFromParams(req.params);
  if (!wfId) return res.status(404).json({ error: 'not_found' });

  const webhook = await createWebhook(req.user!.id, wfId);
  if (!webhook) return res.status(404).json({ error: 'not_found' });

  res.status(201).json({ webhook: serialize(webhook) });
});

workflowWebhooksRouter.get('/', async (req, res) => {
  const wfId = wfIdFromParams(req.params);
  if (!wfId) return res.status(404).json({ error: 'not_found' });

  const webhooks = await listWebhooksForWorkflow(req.user!.id, wfId);
  res.json({ webhooks: webhooks.map(serialize) });
});

function serialize(w: {
  id: string;
  workflow_id: string;
  path_token: string;
  enabled: boolean;
  created_at: Date;
  last_triggered_at: Date | null;
}) {
  return {
    id: w.id,
    workflow_id: w.workflow_id,
    path_token: w.path_token,
    enabled: w.enabled,
    created_at: w.created_at,
    last_triggered_at: w.last_triggered_at,
  };
}
