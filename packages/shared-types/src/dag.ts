import { z } from 'zod';

/**
 * Canonical zod schemas for the Helmsman DAG (master prompt §10.6,
 * ARCHITECTURE.md §6).
 *
 * Per-node `config` is validated against the registry's per-type zod schema
 * *separately* by `validateDag()` — at the schema level here, `config` is
 * `unknown` so a DAG can round-trip even if the registry adds a new type
 * later. Shape-level violations (missing fields, wrong types) are caught here;
 * semantic violations (unknown node type, dangling edges, cycles, template
 * resolution) are caught by `validateDag()`.
 */

/** Node IDs are short, opaque strings; the editor generates them. */
export const nodeIdSchema = z
  .string()
  .min(1)
  .max(64)
  .regex(/^[A-Za-z_][A-Za-z0-9_-]*$/, {
    message: 'node id must start with a letter or underscore and contain only letters, digits, _, -',
  });

export const positionSchema = z.object({
  x: z.number().finite(),
  y: z.number().finite(),
});

export const nodeSchema = z.object({
  id: nodeIdSchema,
  type: z.string().min(1).max(64),
  position: positionSchema,
  /** Validated per-type by the registry; at this layer it's any JSON value. */
  config: z.record(z.unknown()).default({}),
});

export const edgeSchema = z.object({
  source: nodeIdSchema,
  target: nodeIdSchema,
});

export const dagSchema = z.object({
  nodes: z.array(nodeSchema),
  edges: z.array(edgeSchema),
});

export type Position = z.infer<typeof positionSchema>;
export type Node = z.infer<typeof nodeSchema>;
export type Edge = z.infer<typeof edgeSchema>;
export type Dag = z.infer<typeof dagSchema>;
