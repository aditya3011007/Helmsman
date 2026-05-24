import { randomBytes } from 'node:crypto';
import { maybeOne, query, tx } from './query.js';

/**
 * Sprint 7 / S07-01 — webhook query layer.
 *
 * Webhooks are owned transitively through workflows (webhooks.workflow_id
 * → workflows.user_id). Every owner-scoped query JOINs through workflows.
 * `getWebhookByToken` is the ONE exception — it's the public trigger
 * lookup, deliberately not user-scoped. The path_token IS the auth
 * factor for that path (32 chars of URL-safe randomness; ~190 bits).
 */
export interface WebhookRow {
  id: string;
  workflow_id: string;
  path_token: string;
  enabled: boolean;
  created_at: Date;
  last_triggered_at: Date | null;
}

/**
 * Public-trigger lookup. NOT user-scoped — the path_token is the
 * authentication. Disabled webhooks return undefined so the public
 * endpoint can 404 uniformly with "unknown token" (no enumeration leak
 * distinguishing "doesn't exist" from "exists but disabled").
 *
 * Also returns the owning workflow's user_id so the route handler can
 * scope the run-skeleton creation correctly — webhook runs belong to
 * the workflow's owner, not to whoever fired the POST.
 */
export interface WebhookWithOwnerRow extends WebhookRow {
  user_id: string;
}

const TOKEN_BYTES = 24; // 24 bytes → 32 chars base64url → ~190 bits entropy

/**
 * Generate a URL-safe path token. Base64url is the right alphabet for
 * URL-path use — no padding, no `+` / `/` / `=` that would need
 * percent-encoding when echoed back in a URL or copy-pasted into curl.
 * Node's `randomBytes` is CSPRNG-backed.
 */
export function generatePathToken(): string {
  return randomBytes(TOKEN_BYTES).toString('base64url');
}

/**
 * Create a webhook for a workflow the user owns. The ownership check
 * happens inside the same tx as the INSERT so a workflow deleted
 * concurrently can't leave an orphaned webhook (CASCADE handles the
 * inverse but not the "deleted between SELECT and INSERT" race).
 *
 * Returns undefined when the workflow isn't owned by the user (route
 * handler maps to 404).
 */
export async function createWebhook(
  userId: string,
  workflowId: string,
): Promise<WebhookRow | undefined> {
  return tx(async (client) => {
    const owned = await client.query<{ id: string }>(
      `SELECT id FROM workflows WHERE id = $1 AND user_id = $2`,
      [workflowId, userId],
    );
    if (owned.rowCount === 0) return undefined;

    const token = generatePathToken();
    const inserted = await client.query<WebhookRow>(
      `INSERT INTO webhooks (workflow_id, path_token)
       VALUES ($1, $2)
       RETURNING id, workflow_id, path_token, enabled, created_at, last_triggered_at`,
      [workflowId, token],
    );
    return inserted.rows[0];
  });
}

/** List the user's webhooks for a workflow they own. Empty list if not owned. */
export async function listWebhooksForWorkflow(
  userId: string,
  workflowId: string,
): Promise<WebhookRow[]> {
  return query<WebhookRow>(
    `SELECT w.id, w.workflow_id, w.path_token, w.enabled, w.created_at, w.last_triggered_at
       FROM webhooks w
       JOIN workflows wf ON wf.id = w.workflow_id
      WHERE w.workflow_id = $1 AND wf.user_id = $2
      ORDER BY w.created_at DESC`,
    [workflowId, userId],
  );
}

/**
 * Owner-scoped lookup — returns undefined when the webhook doesn't
 * exist OR isn't owned by the user. Route handlers MUST treat both as
 * 404 (no enumeration leak).
 */
export async function getWebhookForUser(
  userId: string,
  webhookId: string,
): Promise<WebhookRow | undefined> {
  return maybeOne<WebhookRow>(
    `SELECT w.id, w.workflow_id, w.path_token, w.enabled, w.created_at, w.last_triggered_at
       FROM webhooks w
       JOIN workflows wf ON wf.id = w.workflow_id
      WHERE w.id = $1 AND wf.user_id = $2`,
    [webhookId, userId],
  );
}

/**
 * Public-trigger lookup. Returns undefined for unknown OR disabled
 * tokens — the route handler 404s either way. Includes the owning
 * user's id so run-skeleton creation can persist correct ownership.
 */
export async function getWebhookByToken(
  token: string,
): Promise<WebhookWithOwnerRow | undefined> {
  return maybeOne<WebhookWithOwnerRow>(
    `SELECT w.id, w.workflow_id, w.path_token, w.enabled, w.created_at, w.last_triggered_at,
            wf.user_id
       FROM webhooks w
       JOIN workflows wf ON wf.id = w.workflow_id
      WHERE w.path_token = $1 AND w.enabled = true`,
    [token],
  );
}

/** Returns true when a row was deleted; false when not found or not owned. */
export async function deleteWebhook(
  userId: string,
  webhookId: string,
): Promise<boolean> {
  const result = await query<{ id: string }>(
    `DELETE FROM webhooks w
      USING workflows wf
      WHERE w.id = $1 AND w.workflow_id = wf.id AND wf.user_id = $2
      RETURNING w.id`,
    [webhookId, userId],
  );
  return result.length > 0;
}

/** Returns the updated row, or undefined when not found / not owned. */
export async function setWebhookEnabled(
  userId: string,
  webhookId: string,
  enabled: boolean,
): Promise<WebhookRow | undefined> {
  const result = await query<WebhookRow>(
    `UPDATE webhooks w
        SET enabled = $3
       FROM workflows wf
      WHERE w.id = $1 AND w.workflow_id = wf.id AND wf.user_id = $2
      RETURNING w.id, w.workflow_id, w.path_token, w.enabled, w.created_at, w.last_triggered_at`,
    [webhookId, userId, enabled],
  );
  return result[0];
}

/**
 * Best-effort timestamp bump. Route handler awaits this only when the
 * synchronous response path doesn't depend on it (it doesn't — the
 * trigger response is "accepted, here's the run_id"). Failures are
 * logged + swallowed by the caller, not propagated — losing a single
 * last_triggered_at update is fine.
 */
export async function recordWebhookTrigger(webhookId: string): Promise<void> {
  await query(
    `UPDATE webhooks SET last_triggered_at = now() WHERE id = $1`,
    [webhookId],
  );
}
