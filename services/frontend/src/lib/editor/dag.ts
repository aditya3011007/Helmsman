import type { Edge, Node } from "@xyflow/react";

import type { Dag } from "@helmsman/shared-types";

/** Data carried on each React Flow node in the editor. */
export interface WorkflowNodeData extends Record<string, unknown> {
  nodeType: string;
  config: Record<string, unknown>;
  // Live-run overlay (Sprint 10): the node's current run status, or undefined
  // in the editor (no animation). One of pending/running/success/failed/
  // skipped/cancelled/delayed.
  runStatus?: string;
}

export type WorkflowRFNode = Node<WorkflowNodeData>;

/** Stable edge id from its endpoints (DAG edges have no id of their own). */
export function edgeId(source: string, target: string): string {
  return `${source}__${target}`;
}

/** DAG JSON → React Flow nodes/edges. */
export function dagToFlow(dag: Dag): { nodes: WorkflowRFNode[]; edges: Edge[] } {
  const nodes: WorkflowRFNode[] = dag.nodes.map((n) => ({
    id: n.id,
    type: "workflow",
    position: { x: n.position.x, y: n.position.y },
    data: { nodeType: n.type, config: (n.config ?? {}) as Record<string, unknown> },
  }));
  const edges: Edge[] = dag.edges.map((e) => ({
    id: edgeId(e.source, e.target),
    source: e.source,
    target: e.target,
  }));
  return { nodes, edges };
}

/** React Flow nodes/edges → DAG JSON (positions rounded to integers). */
export function flowToDag(nodes: WorkflowRFNode[], edges: Edge[]): Dag {
  return {
    nodes: nodes.map((n) => ({
      id: n.id,
      type: n.data.nodeType,
      position: { x: Math.round(n.position.x), y: Math.round(n.position.y) },
      config: n.data.config,
    })),
    edges: edges.map((e) => ({ source: e.source, target: e.target })),
  } as Dag;
}

/** A fresh, schema-valid node id: starts with a letter (nodeIdSchema rule). */
export function newNodeId(): string {
  const rand = Math.random().toString(36).slice(2, 8);
  return `n_${rand}`;
}
