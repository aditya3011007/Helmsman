/**
 * Helmsman DAG templating-string format.
 *
 * Inside a node's `config`, any string value MAY contain template references
 * of the form `{{<nodeId>.<field>(.<subfield>)*}}`. The engine resolves these
 * at execution time against the recorded outputs of upstream nodes (see
 * ARCHITECTURE.md §6).
 *
 * Validation rules (enforced at workflow-save time, BEFORE the engine sees it):
 *   1. Token must match the regex below.
 *   2. The referenced `nodeId` must exist in the DAG.
 *   3. The referenced `nodeId` must be an ancestor of the node containing the
 *      template (i.e., the dependency must be expressible in the DAG).
 *
 * Rule 1 lives here. Rules 2–3 are enforced by `validateDag()` because they
 * need DAG-wide context.
 */

/**
 * Permissive token regex: any sequence of `{{ ... }}` pairs interspersed with
 * literal text. We then re-parse each match to validate its internal shape.
 */
const TEMPLATE_TOKEN_RE = /\{\{([^{}]*)\}\}/g;

/** Internal shape of a single token: `nodeId.field[.subfield...]`. */
const TEMPLATE_INNER_RE =
  /^\s*([A-Za-z_][A-Za-z0-9_]*)(\.[A-Za-z_][A-Za-z0-9_]*)+\s*$/;

export interface ParsedTemplate {
  /** The original substring including the `{{` / `}}` braces. */
  raw: string;
  /** The referenced node id (first segment). */
  nodeId: string;
  /** All path segments after the node id. */
  path: string[];
}

/**
 * Find and parse every template token in a string. Returns one entry per
 * `{{...}}` found; `null` if any token is structurally malformed.
 */
export function parseTemplates(input: string): ParsedTemplate[] | null {
  const results: ParsedTemplate[] = [];
  for (const match of input.matchAll(TEMPLATE_TOKEN_RE)) {
    const raw = match[0];
    const inner = match[1] ?? '';
    const m = TEMPLATE_INNER_RE.exec(inner);
    if (!m) return null;
    const segments = inner.trim().split('.');
    const [nodeId, ...path] = segments;
    if (!nodeId || path.length === 0) return null;
    results.push({ raw, nodeId, path });
  }
  return results;
}

/**
 * Recursively walk an arbitrary JSON-like value, returning every parsed
 * template found in any string. Returns `null` if any string contained a
 * structurally invalid template.
 */
export function collectTemplates(value: unknown): ParsedTemplate[] | null {
  const out: ParsedTemplate[] = [];
  const ok = walk(value, out);
  return ok ? out : null;
}

function walk(value: unknown, out: ParsedTemplate[]): boolean {
  if (typeof value === 'string') {
    const parsed = parseTemplates(value);
    if (parsed === null) return false;
    out.push(...parsed);
    return true;
  }
  if (Array.isArray(value)) {
    for (const item of value) {
      if (!walk(item, out)) return false;
    }
    return true;
  }
  if (value !== null && typeof value === 'object') {
    for (const v of Object.values(value as Record<string, unknown>)) {
      if (!walk(v, out)) return false;
    }
    return true;
  }
  return true; // numbers, booleans, null, undefined — no templates inside
}
