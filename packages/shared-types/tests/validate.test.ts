import { describe, expect, it } from 'vitest';
import { validateDag } from '../src/validate.js';

const minimalNode = (id: string, type = 'trigger.manual', config: Record<string, unknown> = {}) => ({
  id,
  type,
  position: { x: 0, y: 0 },
  config,
});

describe('validateDag — happy paths', () => {
  it('accepts the §10.6 example DAG (linear, valid templates)', () => {
    const dag = {
      nodes: [
        minimalNode('n1', 'trigger.manual'),
        minimalNode('n2', 'action.http', { method: 'GET', url: 'https://example.com' }),
        minimalNode('n3', 'ai.summarize', {
          prompt: 'Summarize this',
          input: '{{n2.body}}',
        }),
      ],
      edges: [
        { source: 'n1', target: 'n2' },
        { source: 'n2', target: 'n3' },
      ],
    };
    const r = validateDag(dag);
    expect(r.ok).toBe(true);
  });

  it('accepts an empty DAG (zero nodes, zero edges)', () => {
    expect(validateDag({ nodes: [], edges: [] }).ok).toBe(true);
  });
});

describe('validateDag — shape failures', () => {
  it('rejects missing nodes/edges keys', () => {
    const r = validateDag({});
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors.every((e) => e.code === 'SHAPE')).toBe(true);
  });

  it('rejects a node missing the type field', () => {
    const r = validateDag({
      nodes: [{ id: 'n1', position: { x: 0, y: 0 }, config: {} }],
      edges: [],
    });
    expect(r.ok).toBe(false);
  });

  it('rejects a malformed node id', () => {
    const r = validateDag({
      nodes: [{ id: '1bad', type: 'trigger.manual', position: { x: 0, y: 0 }, config: {} }],
      edges: [],
    });
    expect(r.ok).toBe(false);
  });
});

describe('validateDag — semantic failures', () => {
  it('rejects duplicate node ids', () => {
    const r = validateDag({
      nodes: [minimalNode('n1'), minimalNode('n1')],
      edges: [],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors.some((e) => e.code === 'DUPLICATE_NODE_ID')).toBe(true);
  });

  it('rejects an unknown node type', () => {
    const r = validateDag({
      nodes: [minimalNode('n1', 'fictional.type')],
      edges: [],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      const err = r.errors.find((e) => e.code === 'UNKNOWN_NODE_TYPE');
      expect(err?.nodes).toEqual(['n1']);
    }
  });

  it('rejects bad per-node config', () => {
    const r = validateDag({
      nodes: [minimalNode('n1', 'action.http', { method: 'TEAPOT', url: 'x' })],
      edges: [],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors.some((e) => e.code === 'BAD_NODE_CONFIG')).toBe(true);
  });

  it('rejects a self-loop edge', () => {
    const r = validateDag({
      nodes: [minimalNode('a')],
      edges: [{ source: 'a', target: 'a' }],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors.some((e) => e.code === 'SELF_LOOP')).toBe(true);
  });

  it('rejects a dangling edge', () => {
    const r = validateDag({
      nodes: [minimalNode('a')],
      edges: [{ source: 'a', target: 'b' }],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      const err = r.errors.find((e) => e.code === 'DANGLING_EDGE');
      expect(err?.nodes).toEqual(['b']);
    }
  });

  it('rejects a cycle, naming the offending nodes', () => {
    const r = validateDag({
      nodes: [minimalNode('a'), minimalNode('b'), minimalNode('c')],
      edges: [
        { source: 'a', target: 'b' },
        { source: 'b', target: 'c' },
        { source: 'c', target: 'a' },
      ],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      const err = r.errors.find((e) => e.code === 'CYCLE');
      expect(err).toBeDefined();
      expect(new Set(err?.nodes)).toEqual(new Set(['a', 'b', 'c']));
    }
  });

  it('rejects a malformed template token', () => {
    const r = validateDag({
      nodes: [
        minimalNode('n1', 'action.http', { method: 'GET', url: 'http://x/{{n2}}' }),
      ],
      edges: [],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors.some((e) => e.code === 'BAD_TEMPLATE')).toBe(true);
  });

  it('rejects a template referencing an unknown node', () => {
    const r = validateDag({
      nodes: [minimalNode('n1', 'action.http', { method: 'GET', url: 'http://{{ghost.url}}' })],
      edges: [],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      const err = r.errors.find((e) => e.code === 'TEMPLATE_UNKNOWN_NODE');
      expect(err?.nodes).toContain('ghost');
    }
  });

  it('rejects a template referencing a non-ancestor (downstream/sibling) node', () => {
    // n1 → n2; n3 in a separate component references n2 even though n3 isn't downstream of n2.
    const r = validateDag({
      nodes: [
        minimalNode('n1', 'trigger.manual'),
        minimalNode('n2', 'action.http', { method: 'GET', url: 'http://x' }),
        minimalNode('n3', 'action.http', { method: 'GET', url: 'http://x/{{n2.body}}' }),
      ],
      edges: [{ source: 'n1', target: 'n2' }],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors.some((e) => e.code === 'TEMPLATE_NOT_ANCESTOR')).toBe(true);
  });

  it('accepts a template referencing a transitive ancestor', () => {
    const r = validateDag({
      nodes: [
        minimalNode('n1', 'trigger.manual'),
        minimalNode('n2', 'action.http', { method: 'GET', url: 'http://x' }),
        minimalNode('n3', 'action.http', { method: 'GET', url: 'http://x/{{n1.fired}}' }),
      ],
      edges: [
        { source: 'n1', target: 'n2' },
        { source: 'n2', target: 'n3' },
      ],
    });
    expect(r.ok).toBe(true);
  });
});
