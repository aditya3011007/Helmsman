import type { Dag } from './dag.js';

/**
 * DFS cycle detection on a DAG.
 *
 * O(V + E). On a cycle, returns the cycle in traversal order (node IDs).
 * On success, returns `{ hasCycle: false }`.
 *
 * The algorithm walks the graph from every unvisited node, coloring vertices
 * white → grey (on stack) → black (fully explored). An edge to a grey vertex
 * closes a cycle; we reconstruct the cycle path from the recursion stack.
 *
 * Self-loops (an edge `source === target`) are detected as a 1-node cycle.
 */
export type CycleResult = { hasCycle: false } | { hasCycle: true; cycle: string[] };

type Color = 0 | 1 | 2; // 0 white, 1 grey, 2 black

export function detectCycle(dag: Dag): CycleResult {
  const adj = new Map<string, string[]>();
  for (const node of dag.nodes) adj.set(node.id, []);
  for (const edge of dag.edges) {
    // Edges may reference nodes that don't exist — that's a separate validation
    // error. We tolerate it here so cycle detection doesn't crash on bad input.
    if (!adj.has(edge.source)) continue;
    if (edge.source === edge.target) {
      return { hasCycle: true, cycle: [edge.source] };
    }
    adj.get(edge.source)!.push(edge.target);
  }

  const color = new Map<string, Color>();
  for (const id of adj.keys()) color.set(id, 0);

  for (const start of adj.keys()) {
    if (color.get(start) !== 0) continue;
    const stack: { id: string; iter: Iterator<string> }[] = [
      { id: start, iter: (adj.get(start) ?? [])[Symbol.iterator]() },
    ];
    color.set(start, 1);

    while (stack.length > 0) {
      const top = stack[stack.length - 1]!;
      const next = top.iter.next();
      if (next.done) {
        color.set(top.id, 2);
        stack.pop();
        continue;
      }
      const child = next.value;
      // Children that aren't in the node set are ignored (dangling-edge case).
      if (!adj.has(child)) continue;
      const c = color.get(child);
      if (c === 0) {
        color.set(child, 1);
        stack.push({ id: child, iter: (adj.get(child) ?? [])[Symbol.iterator]() });
      } else if (c === 1) {
        // Found a back-edge into our current stack. Slice the stack from the
        // first occurrence of `child` to recover the cycle.
        const idx = stack.findIndex((f) => f.id === child);
        const cycle = stack.slice(idx).map((f) => f.id);
        return { hasCycle: true, cycle };
      }
    }
  }
  return { hasCycle: false };
}

/**
 * Topological sort, level-grouped (master prompt §10.5 / Sprint 4 prerequisite).
 * Returns levels where every node in level `i` has all its parents in levels
 * `< i`, suitable for parallel-branch dispatch.
 *
 * Throws if the DAG contains a cycle; call `detectCycle` first if you need to
 * distinguish that case explicitly.
 */
export function topoLevels(dag: Dag): string[][] {
  const indegree = new Map<string, number>();
  const adj = new Map<string, string[]>();
  for (const node of dag.nodes) {
    indegree.set(node.id, 0);
    adj.set(node.id, []);
  }
  for (const edge of dag.edges) {
    if (!adj.has(edge.source) || !adj.has(edge.target)) continue;
    adj.get(edge.source)!.push(edge.target);
    indegree.set(edge.target, (indegree.get(edge.target) ?? 0) + 1);
  }

  const levels: string[][] = [];
  let frontier = [...indegree.entries()].filter(([, d]) => d === 0).map(([id]) => id);
  const visited = new Set<string>();

  while (frontier.length > 0) {
    levels.push([...frontier]);
    const next: string[] = [];
    for (const id of frontier) {
      visited.add(id);
      for (const child of adj.get(id) ?? []) {
        const d = (indegree.get(child) ?? 0) - 1;
        indegree.set(child, d);
        if (d === 0) next.push(child);
      }
    }
    frontier = next;
  }

  if (visited.size !== dag.nodes.length) {
    throw new Error('topoLevels called on a DAG with a cycle');
  }
  return levels;
}
