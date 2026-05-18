import { describe, expect, it } from 'vitest';
import { detectCycle, topoLevels } from '../src/cycle.js';
import type { Dag } from '../src/dag.js';

const node = (id: string) => ({ id, type: 'trigger.manual', position: { x: 0, y: 0 }, config: {} });

describe('detectCycle', () => {
  it('linear DAG has no cycle', () => {
    const dag: Dag = {
      nodes: [node('a'), node('b'), node('c')],
      edges: [
        { source: 'a', target: 'b' },
        { source: 'b', target: 'c' },
      ],
    };
    expect(detectCycle(dag).hasCycle).toBe(false);
  });

  it('diamond DAG has no cycle', () => {
    const dag: Dag = {
      nodes: [node('a'), node('b'), node('c'), node('d')],
      edges: [
        { source: 'a', target: 'b' },
        { source: 'a', target: 'c' },
        { source: 'b', target: 'd' },
        { source: 'c', target: 'd' },
      ],
    };
    expect(detectCycle(dag).hasCycle).toBe(false);
  });

  it('self-loop is detected', () => {
    const dag: Dag = { nodes: [node('a')], edges: [{ source: 'a', target: 'a' }] };
    const r = detectCycle(dag);
    expect(r).toEqual({ hasCycle: true, cycle: ['a'] });
  });

  it('2-cycle is detected', () => {
    const dag: Dag = {
      nodes: [node('a'), node('b')],
      edges: [
        { source: 'a', target: 'b' },
        { source: 'b', target: 'a' },
      ],
    };
    const r = detectCycle(dag);
    expect(r.hasCycle).toBe(true);
    if (r.hasCycle) expect(new Set(r.cycle)).toEqual(new Set(['a', 'b']));
  });

  it('3-cycle inside a larger graph is detected', () => {
    const dag: Dag = {
      nodes: [node('s'), node('a'), node('b'), node('c'), node('t')],
      edges: [
        { source: 's', target: 'a' },
        { source: 'a', target: 'b' },
        { source: 'b', target: 'c' },
        { source: 'c', target: 'a' }, // back-edge → cycle a→b→c→a
        { source: 'a', target: 't' },
      ],
    };
    const r = detectCycle(dag);
    expect(r.hasCycle).toBe(true);
    if (r.hasCycle) expect(new Set(r.cycle)).toEqual(new Set(['a', 'b', 'c']));
  });

  it('tolerates dangling edges (no crash, no false cycle)', () => {
    const dag: Dag = {
      nodes: [node('a'), node('b')],
      edges: [
        { source: 'a', target: 'b' },
        { source: 'a', target: 'ghost' }, // ghost not in nodes
        { source: 'ghost2', target: 'b' },
      ],
    };
    expect(detectCycle(dag).hasCycle).toBe(false);
  });
});

describe('topoLevels', () => {
  it('groups parallel branches into the same level', () => {
    const dag: Dag = {
      nodes: [node('a'), node('b'), node('c'), node('d')],
      edges: [
        { source: 'a', target: 'b' },
        { source: 'a', target: 'c' },
        { source: 'b', target: 'd' },
        { source: 'c', target: 'd' },
      ],
    };
    const levels = topoLevels(dag);
    expect(levels).toHaveLength(3);
    expect(levels[0]).toEqual(['a']);
    expect(new Set(levels[1])).toEqual(new Set(['b', 'c']));
    expect(levels[2]).toEqual(['d']);
  });

  it('throws on a cyclic DAG', () => {
    const dag: Dag = {
      nodes: [node('a'), node('b')],
      edges: [
        { source: 'a', target: 'b' },
        { source: 'b', target: 'a' },
      ],
    };
    expect(() => topoLevels(dag)).toThrow(/cycle/i);
  });
});
