import { z } from 'zod';
import { dagSchema, type Dag } from './dag.js';
import { getNodeDescriptor } from './registry.js';
import { detectCycle } from './cycle.js';
import { collectTemplates } from './templating.js';

export type ValidationErrorCode =
  | 'SHAPE'
  | 'DUPLICATE_NODE_ID'
  | 'UNKNOWN_NODE_TYPE'
  | 'BAD_NODE_CONFIG'
  | 'DANGLING_EDGE'
  | 'SELF_LOOP'
  | 'CYCLE'
  | 'BAD_TEMPLATE'
  | 'TEMPLATE_UNKNOWN_NODE'
  | 'TEMPLATE_NOT_ANCESTOR';

export interface ValidationError {
  code: ValidationErrorCode;
  message: string;
  path?: (string | number)[];
  nodes?: string[];
}

export type ValidateResult =
  | { ok: true; dag: Dag }
  | { ok: false; errors: ValidationError[] };

/**
 * Single entry point for DAG validation. Composes:
 *   1. zod shape validation
 *   2. duplicate-node-id check
 *   3. per-node config validation against the registry
 *   4. dangling-edge + self-loop check
 *   5. cycle detection
 *   6. template-string structural validation + ancestor reachability
 */
export function validateDag(input: unknown): ValidateResult {
  // 1. Shape.
  const shape = dagSchema.safeParse(input);
  if (!shape.success) {
    return { ok: false, errors: zodIssuesToErrors(shape.error) };
  }
  const dag = shape.data;
  const errors: ValidationError[] = [];

  // 2. Duplicate node IDs.
  const idCounts = new Map<string, number>();
  for (const node of dag.nodes) {
    idCounts.set(node.id, (idCounts.get(node.id) ?? 0) + 1);
  }
  for (const [id, count] of idCounts) {
    if (count > 1) {
      errors.push({
        code: 'DUPLICATE_NODE_ID',
        message: `Node id "${id}" appears ${count} times`,
        nodes: [id],
      });
    }
  }

  // 3. Per-node config validation.
  for (let i = 0; i < dag.nodes.length; i += 1) {
    const node = dag.nodes[i]!;
    const desc = getNodeDescriptor(node.type);
    if (!desc) {
      errors.push({
        code: 'UNKNOWN_NODE_TYPE',
        message: `Unknown node type "${node.type}"`,
        path: ['nodes', i, 'type'],
        nodes: [node.id],
      });
      continue;
    }
    const cfg = desc.configSchema.safeParse(node.config);
    if (!cfg.success) {
      errors.push({
        code: 'BAD_NODE_CONFIG',
        message: `Invalid config for node "${node.id}" (type ${node.type}): ${formatIssue(cfg.error)}`,
        path: ['nodes', i, 'config'],
        nodes: [node.id],
      });
    }
  }

  // 4. Edge validity.
  const nodeIds = new Set(dag.nodes.map((n) => n.id));
  for (let i = 0; i < dag.edges.length; i += 1) {
    const edge = dag.edges[i]!;
    if (edge.source === edge.target) {
      errors.push({
        code: 'SELF_LOOP',
        message: `Self-loop on node "${edge.source}"`,
        path: ['edges', i],
        nodes: [edge.source],
      });
      continue;
    }
    const missing: string[] = [];
    if (!nodeIds.has(edge.source)) missing.push(edge.source);
    if (!nodeIds.has(edge.target)) missing.push(edge.target);
    if (missing.length > 0) {
      errors.push({
        code: 'DANGLING_EDGE',
        message: `Edge references unknown node(s): ${missing.join(', ')}`,
        path: ['edges', i],
        nodes: missing,
      });
    }
  }

  // 5. Cycle detection (only if edges look sane enough — detectCycle tolerates
  // dangling edges, so we can safely run it regardless).
  const cycleResult = detectCycle(dag);
  if (cycleResult.hasCycle) {
    errors.push({
      code: 'CYCLE',
      message: `Cycle detected: ${cycleResult.cycle.join(' → ')} → ${cycleResult.cycle[0]}`,
      nodes: cycleResult.cycle,
    });
  }

  // 6. Templates: structural validity, target-node existence, ancestor check.
  const ancestors = cycleResult.hasCycle ? null : buildAncestorMap(dag);
  for (let i = 0; i < dag.nodes.length; i += 1) {
    const node = dag.nodes[i]!;
    const tokens = collectTemplates(node.config);
    if (tokens === null) {
      errors.push({
        code: 'BAD_TEMPLATE',
        message: `Node "${node.id}" config contains a malformed template token`,
        path: ['nodes', i, 'config'],
        nodes: [node.id],
      });
      continue;
    }
    for (const t of tokens) {
      if (!nodeIds.has(t.nodeId)) {
        errors.push({
          code: 'TEMPLATE_UNKNOWN_NODE',
          message: `Template ${t.raw} in node "${node.id}" references unknown node "${t.nodeId}"`,
          path: ['nodes', i, 'config'],
          nodes: [node.id, t.nodeId],
        });
        continue;
      }
      if (ancestors && t.nodeId !== node.id && !ancestors.get(node.id)?.has(t.nodeId)) {
        errors.push({
          code: 'TEMPLATE_NOT_ANCESTOR',
          message: `Template ${t.raw} in node "${node.id}" references "${t.nodeId}" which is not an ancestor`,
          path: ['nodes', i, 'config'],
          nodes: [node.id, t.nodeId],
        });
      }
    }
  }

  if (errors.length > 0) return { ok: false, errors };
  return { ok: true, dag };
}

// ─── helpers ────────────────────────────────────────────────────────────────

function zodIssuesToErrors(err: z.ZodError): ValidationError[] {
  return err.issues.map((i) => ({
    code: 'SHAPE',
    message: i.message,
    path: i.path as (string | number)[],
  }));
}

function formatIssue(err: z.ZodError): string {
  return err.issues
    .map((i) => `${i.path.join('.') || '<root>'}: ${i.message}`)
    .join('; ');
}

/** Build a map node-id → set of ancestor node-ids (transitive). */
function buildAncestorMap(dag: Dag): Map<string, Set<string>> {
  const parents = new Map<string, Set<string>>();
  for (const node of dag.nodes) parents.set(node.id, new Set());
  for (const edge of dag.edges) {
    if (parents.has(edge.target) && dag.nodes.some((n) => n.id === edge.source)) {
      parents.get(edge.target)!.add(edge.source);
    }
  }

  const ancestors = new Map<string, Set<string>>();
  const memo = new Map<string, Set<string>>();

  function resolve(id: string, stack: Set<string>): Set<string> {
    if (memo.has(id)) return memo.get(id)!;
    if (stack.has(id)) return new Set(); // cycle — caller already detected it; stop recursing
    stack.add(id);
    const acc = new Set<string>();
    for (const p of parents.get(id) ?? []) {
      acc.add(p);
      for (const pp of resolve(p, stack)) acc.add(pp);
    }
    stack.delete(id);
    memo.set(id, acc);
    return acc;
  }

  for (const node of dag.nodes) {
    ancestors.set(node.id, resolve(node.id, new Set()));
  }
  return ancestors;
}
