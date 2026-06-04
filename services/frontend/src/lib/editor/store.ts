import {
  type Connection,
  type Edge,
  type EdgeChange,
  type NodeChange,
  addEdge,
  applyEdgeChanges,
  applyNodeChanges,
} from "@xyflow/react";
import { create } from "zustand";

import { getNodeDescriptor } from "@helmsman/shared-types";

import { type WorkflowRFNode, edgeId, newNodeId } from "./dag";
import { defaultConfig } from "./zod-form";

interface EditorState {
  nodes: WorkflowRFNode[];
  edges: Edge[];
  selectedId: string | null;
  dirty: boolean;

  load: (nodes: WorkflowRFNode[], edges: Edge[]) => void;
  onNodesChange: (changes: NodeChange[]) => void;
  onEdgesChange: (changes: EdgeChange[]) => void;
  onConnect: (c: Connection) => void;
  addNodeOfType: (type: string, position: { x: number; y: number }) => void;
  updateConfig: (id: string, config: Record<string, unknown>) => void;
  deleteNode: (id: string) => void;
  select: (id: string | null) => void;
  markSaved: () => void;
}

export const useEditorStore = create<EditorState>((set, get) => ({
  nodes: [],
  edges: [],
  selectedId: null,
  dirty: false,

  load: (nodes, edges) =>
    set({ nodes, edges, selectedId: null, dirty: false }),

  onNodesChange: (changes) =>
    set((s) => ({
      nodes: applyNodeChanges(changes, s.nodes) as WorkflowRFNode[],
      // Position drags + selection toggles shouldn't all flag dirty; only
      // structural changes (add/remove/position) do.
      dirty:
        s.dirty ||
        changes.some((c) => c.type === "position" || c.type === "remove" || c.type === "add"),
    })),

  onEdgesChange: (changes) =>
    set((s) => ({
      edges: applyEdgeChanges(changes, s.edges),
      dirty: s.dirty || changes.some((c) => c.type === "remove" || c.type === "add"),
    })),

  onConnect: (c) =>
    set((s) => {
      if (!c.source || !c.target || c.source === c.target) return s; // no self-loops
      const id = edgeId(c.source, c.target);
      if (s.edges.some((e) => e.id === id)) return s; // no duplicate edge
      return { edges: addEdge({ ...c, id }, s.edges), dirty: true };
    }),

  addNodeOfType: (type, position) => {
    const descriptor = getNodeDescriptor(type);
    if (!descriptor) return;
    const node: WorkflowRFNode = {
      id: newNodeId(),
      type: "workflow",
      position,
      data: { nodeType: type, config: defaultConfig(descriptor.configSchema) },
    };
    set((s) => ({ nodes: [...s.nodes, node], selectedId: node.id, dirty: true }));
  },

  updateConfig: (id, config) =>
    set((s) => ({
      nodes: s.nodes.map((n) =>
        n.id === id ? { ...n, data: { ...n.data, config } } : n,
      ),
      dirty: true,
    })),

  deleteNode: (id) =>
    set((s) => ({
      nodes: s.nodes.filter((n) => n.id !== id),
      edges: s.edges.filter((e) => e.source !== id && e.target !== id),
      selectedId: s.selectedId === id ? null : s.selectedId,
      dirty: true,
    })),

  select: (id) => set({ selectedId: id }),

  markSaved: () => set({ dirty: false }),
}));

/** Selector helper: the currently-selected node (or undefined). */
export function useSelectedNode(): WorkflowRFNode | undefined {
  const { nodes, selectedId } = useEditorStore();
  return nodes.find((n) => n.id === selectedId);
}
