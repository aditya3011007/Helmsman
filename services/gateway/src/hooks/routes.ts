import { Router } from 'express';
import type { Request } from 'express';
import { validateDag } from '@helmsman/shared-types';
import { getWebhookByToken, recordWebhookTrigger } from '../db/webhooks.js';
import { getLatestVersion } from '../db/workflows.js';
import { createRunSkeleton } from '../db/runs.js';
import { getRedis } from '../redis/client.js';
import { checkRateLimit } from '../middleware/rateLimit.js';

/**
 * Sprint 7 / S07-01 — public webhook trigger.
 *
 *   POST /hooks/:token
 *
 * NO auth. The path_token is the authentication factor (~190 bits of
 * URL-safe randomness, generated server-side at webhook creation).
 * Token-only is the n8n / Zapier / Make standard for webhook URLs.
 * Sprint 11+ may extend with optional HMAC signature verification.
 *
 * Per-token rate limit (60 req/min) using the same Redis sliding
 * window that the global rate limiter uses, keyed by `hook:<token>`.
 * The global limiter is NOT applied to /hooks (it's mounted before
 * the global limiter in app.ts) so a noisy webhook can't drain the
 * IP-scoped bucket for the rest of the API.
 *
 * Body size limit comes from express.json({limit:'256kb'}) in
 * buildApp — payloads larger than that get a 413 from express before
 * the route handler runs.
 */
export const hooksRouter = Router();

// Channel match: engine's dispatcher consumer BLPOPs this list
// (Sprint 7 / S07-03). The notification carries only the run_id;
// the consumer re-loads the full run + node_runs from Postgres.
const RunsPendingList = 'helmsman:runs:pending';

const HOOK_RATE_LIMIT = 60; // per minute, per token

// Headers that MUST NOT be echoed into trigger_payload:
//   • cookie, authorization — auth secrets must not leak into the run
//     output stream (workflow runs are visible to the owner; a webhook
//     POSTed by an upstream system might carry the upstream's auth).
//   • x-forwarded-* / forwarded — proxy chain PII (real client IP);
//     we don't need them downstream and they're easy to log accidentally.
//   • set-cookie — response-only header, but defensive.
const HEADER_BLOCKLIST = new Set<string>([
  'cookie',
  'authorization',
  'proxy-authorization',
  'set-cookie',
  'x-forwarded-for',
  'x-forwarded-host',
  'x-forwarded-proto',
  'x-real-ip',
  'forwarded',
]);

function safeHeaders(req: Request): Record<string, string | string[]> {
  const out: Record<string, string | string[]> = {};
  for (const [k, v] of Object.entries(req.headers)) {
    if (HEADER_BLOCKLIST.has(k.toLowerCase())) continue;
    if (v === undefined) continue;
    out[k] = v;
  }
  return out;
}

hooksRouter.post('/:token', async (req, res) => {
  const token = req.params.token;
  // Cheap defensive check before any DB work — the path_token is a
  // base64url of 24 random bytes (32 chars). Anything outside that
  // shape is definitely not a real token; 404 uniformly.
  if (!token || !/^[A-Za-z0-9_-]{8,128}$/.test(token)) {
    return res.status(404).json({ error: 'not_found' });
  }

  // Per-token rate limit — bucket key DOES NOT include the IP so a
  // distributed-source attack against a single token is still
  // bounded. The dedicated bucket means a noisy hook doesn't starve
  // the API's IP-scoped global bucket.
  const rl = await checkRateLimit(`hook:${token}`, HOOK_RATE_LIMIT);
  res.setHeader('RateLimit-Limit', String(rl.limit));
  res.setHeader('RateLimit-Remaining', String(rl.remaining));
  res.setHeader('RateLimit-Reset', String(rl.resetSeconds));
  if (!rl.allowed) {
    res.setHeader('Retry-After', String(rl.resetSeconds));
    return res.status(429).json({
      error: 'rate_limited',
      message: 'Too many requests for this webhook token',
      retryAfter: rl.resetSeconds,
    });
  }

  const webhook = await getWebhookByToken(token);
  if (!webhook) {
    // Unknown OR disabled → uniform 404. Don't distinguish (no
    // enumeration leak, no "this token exists but is off" hint).
    return res.status(404).json({ error: 'not_found' });
  }

  const version = await getLatestVersion(webhook.workflow_id);
  if (!version) {
    // Workflow exists (CASCADE would have deleted the webhook
    // otherwise) but has no versions. Extremely unusual — workflow
    // creation always lands a v1 in the same tx — but defensive.
    return res.status(409).json({
      error: 'no_workflow_version',
      message: 'Webhook target workflow has no versions',
    });
  }

  // Re-validate the stored DAG before creating the run skeleton: a
  // node-type-registry change between save and trigger could mean
  // the stored DAG no longer parses. validateDag returns the typed
  // Dag on success, which we hand to createRunSkeleton.
  const dagCheck = validateDag(version.dag_json);
  if (!dagCheck.ok) {
    return res.status(422).json({
      error: 'invalid_dag',
      message: 'Stored workflow version no longer validates',
      errors: dagCheck.errors,
    });
  }

  const triggerPayload = {
    body: req.body ?? null,
    headers: safeHeaders(req),
    query: req.query,
  };

  let runId: string;
  try {
    const created = await createRunSkeleton({
      workflowId: webhook.workflow_id,
      versionId: version.id,
      triggerType: 'webhook',
      triggerPayload,
      dag: dagCheck.dag,
    });
    runId = created.runId;
  } catch (err) {
    req.log?.error({ err, token }, 'create run skeleton failed');
    return res.status(500).json({ error: 'internal_error' });
  }

  // RPUSH first, then best-effort timestamp bump — the run is
  // already in Postgres at this point, so the response is
  // committable even if either of the next two fails.
  try {
    await getRedis().rpush(RunsPendingList, runId);
  } catch (err) {
    // Engine's dispatcher consumer can also detect new runs via a
    // periodic sweep of `runs WHERE status='running' AND id NOT IN
    // (...in-progress...)` if we ever want belt-and-suspenders.
    // For Sprint 7 we accept the loss-on-redis-blip and surface the
    // run to the user — they can query it via /runs (Sprint 10).
    req.log?.warn({ err, runId }, 'hooks: rpush failed; engine consumer may not pick up immediately');
  }

  // Don't await — last_triggered_at is best-effort. A failed bump
  // doesn't change the user-visible outcome.
  recordWebhookTrigger(webhook.id).catch((err: unknown) => {
    req.log?.warn({ err, webhookId: webhook.id }, 'hooks: last_triggered_at bump failed');
  });

  res.status(202).json({
    run_id: runId,
    accepted_at: new Date().toISOString(),
  });
});
