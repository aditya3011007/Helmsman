import { z } from 'zod';

/**
 * Helmsman node-type registry.
 *
 * Each entry declares one valid node type, its display metadata, and the zod
 * schema for its `config` field. The DAG validator (`validateDag()`) checks
 * every node's `type` against this registry and runs the matching config
 * schema against the node's `config`.
 *
 * Adding a new node type = adding a new entry here. Engine executors in
 * services/worker (Sprint 5+) register against the same `type` string.
 * This is the plugin seam the master prompt §10.5 / Sprint 11 calls out.
 */

export type NodeCategory = 'trigger' | 'action' | 'logic' | 'ai';

export interface NodeTypeDescriptor {
  type: string;
  category: NodeCategory;
  label: string;
  configSchema: z.ZodTypeAny;
}

// ─── Reusable config fragments ──────────────────────────────────────────────

const httpHeaders = z.record(z.string()).default({});
const httpMethod = z.enum(['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD']);

/**
 * Per-node retry policy override. Sprint 6 / ADR-018.
 *
 * Worker reads these at retry-decision time and merges them with the
 * worker-global defaults (env JOB_BASE_DELAY_MS / JOB_MAX_DELAY_MS /
 * JOB_MAX_ATTEMPTS). Unset fields keep the global value.
 *
 * Bounds:
 *   maxAttempts  : 1..20         (above this, use the DLQ flow)
 *   baseDelayMs  : 1..60_000     (1ms..1min)
 *   maxDelayMs   : 1..3_600_000  (1ms..1h)
 */
const retryConfig = z
  .object({
    maxAttempts: z.number().int().min(1).max(20).optional(),
    baseDelayMs: z.number().int().positive().max(60_000).optional(),
    maxDelayMs: z.number().int().positive().max(3_600_000).optional(),
  })
  .strict();

// ─── Per-type config schemas ────────────────────────────────────────────────

const triggerManualConfig = z.object({}).strict();

const triggerWebhookConfig = z
  .object({
    /** Optional human-friendly path token; if omitted, generated server-side. */
    pathToken: z
      .string()
      .min(8)
      .max(64)
      .regex(/^[A-Za-z0-9_-]+$/)
      .optional(),
  })
  .strict();

const actionHttpConfig = z
  .object({
    method: httpMethod,
    url: z.string().min(1),
    headers: httpHeaders,
    body: z.unknown().optional(),
    timeoutMs: z.number().int().positive().max(60_000).default(15_000),
    /** Optional stored-credential id (Sprint 11 / S11-04). The worker loads +
     * decrypts it and injects the secret per the credential's type (e.g. a
     * bearer Authorization header) — the secret never appears in the DAG. */
    credentialId: z.string().uuid().optional(),
    retry: retryConfig.optional(),
  })
  .strict();

const actionTransformConfig = z
  .object({
    /** JSON mapping; values may contain `{{nodeId.field}}` templates. */
    mapping: z.record(z.unknown()),
    retry: retryConfig.optional(),
  })
  .strict();

const logicBranchConfig = z
  .object({
    /** Boolean expression evaluated against resolved templates. */
    condition: z.string().min(1),
    retry: retryConfig.optional(),
  })
  .strict();

const actionDelayConfig = z
  .object({
    delayMs: z.number().int().positive().max(24 * 60 * 60 * 1000),
    retry: retryConfig.optional(),
  })
  .strict();

const actionTemplateConfig = z
  .object({
    /** A template string; may contain `{{nodeId.field}}` references. Rendered
     * against upstream outputs; the node outputs `{ rendered: string }`. */
    template: z.string().min(1),
    retry: retryConfig.optional(),
  })
  .strict();

const aiCommonConfig = z.object({
  prompt: z.string().min(1),
  input: z.string().min(1),
  /** Optional provider preference; defaults to the failover chain. */
  provider: z.enum(['auto', 'groq', 'gemini', 'openrouter']).default('auto'),
  retry: retryConfig.optional(),
});

const aiSummarizeConfig = aiCommonConfig
  .extend({
    maxWords: z.number().int().positive().max(2_000).optional(),
  })
  .strict();

const aiClassifyConfig = aiCommonConfig
  .extend({
    labels: z.array(z.string().min(1)).min(2).max(20),
  })
  .strict();

const aiExtractConfig = aiCommonConfig
  .extend({
    /** JSON-Schema of the structure to extract. */
    schema: z.unknown(),
  })
  .strict();

const aiGenerateConfig = aiCommonConfig
  .extend({
    maxTokens: z.number().int().positive().max(4_000).optional(),
    temperature: z.number().min(0).max(2).optional(),
  })
  .strict();

// ─── Registry ───────────────────────────────────────────────────────────────

export const NODE_TYPES: ReadonlyArray<NodeTypeDescriptor> = [
  { type: 'trigger.manual', category: 'trigger', label: 'Manual trigger', configSchema: triggerManualConfig },
  { type: 'trigger.webhook', category: 'trigger', label: 'Webhook trigger', configSchema: triggerWebhookConfig },
  { type: 'action.http', category: 'action', label: 'HTTP request', configSchema: actionHttpConfig },
  { type: 'action.transform', category: 'action', label: 'Transform / map', configSchema: actionTransformConfig },
  { type: 'action.delay', category: 'action', label: 'Delay', configSchema: actionDelayConfig },
  { type: 'action.template', category: 'action', label: 'Template', configSchema: actionTemplateConfig },
  { type: 'logic.branch', category: 'logic', label: 'Conditional branch', configSchema: logicBranchConfig },
  { type: 'ai.summarize', category: 'ai', label: 'AI · Summarize', configSchema: aiSummarizeConfig },
  { type: 'ai.classify', category: 'ai', label: 'AI · Classify', configSchema: aiClassifyConfig },
  { type: 'ai.extract', category: 'ai', label: 'AI · Extract', configSchema: aiExtractConfig },
  { type: 'ai.generate', category: 'ai', label: 'AI · Generate', configSchema: aiGenerateConfig },
] as const;

const TYPE_INDEX: ReadonlyMap<string, NodeTypeDescriptor> = new Map(
  NODE_TYPES.map((d) => [d.type, d]),
);

export function getNodeDescriptor(type: string): NodeTypeDescriptor | undefined {
  return TYPE_INDEX.get(type);
}

export function listNodeTypes(): string[] {
  return NODE_TYPES.map((d) => d.type);
}
