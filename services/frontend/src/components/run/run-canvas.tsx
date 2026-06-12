"use client";

import "@xyflow/react/dist/style.css";

import {
  Background,
  BackgroundVariant,
  Controls,
  MiniMap,
  ReactFlow,
  ReactFlowProvider,
} from "@xyflow/react";
import { useTheme } from "next-themes";
import * as React from "react";

import type { Dag } from "@helmsman/shared-types";

import { WorkflowNode } from "@/components/editor/workflow-node";
import { dagToFlow } from "@/lib/editor/dag";
import { isTerminalStatus } from "@/lib/run/store";

/**
 * Read-only run canvas (Sprint 10 / S10-03). Reuses the editor's React Flow
 * node component + dagToFlow, but with all editing disabled — it overlays the
 * live per-node run status (driving the WorkflowNode animation) onto the
 * exact graph that executed. No palette, drag, connect, or config-save.
 */

const NODE_TYPES = { workflow: WorkflowNode };

export function RunCanvas({
  dag,
  statuses,
  selectedNodeId,
  onSelectNode,
}: {
  dag: Dag;
  statuses: Record<string, string>;
  selectedNodeId?: string | null;
  onSelectNode?: (nodeId: string | null) => void;
}) {
  return (
    <ReactFlowProvider>
      <RunCanvasInner
        dag={dag}
        statuses={statuses}
        selectedNodeId={selectedNodeId}
        onSelectNode={onSelectNode}
      />
    </ReactFlowProvider>
  );
}

function RunCanvasInner({
  dag,
  statuses,
  selectedNodeId,
  onSelectNode,
}: {
  dag: Dag;
  statuses: Record<string, string>;
  selectedNodeId?: string | null;
  onSelectNode?: (nodeId: string | null) => void;
}) {
  const { resolvedTheme } = useTheme();
  const base = React.useMemo(() => dagToFlow(dag), [dag]);

  // Re-derive nodes whenever a status changes so the overlay animates live.
  const nodes = React.useMemo(
    () =>
      base.nodes.map((n) => ({
        ...n,
        selected: n.id === selectedNodeId,
        data: { ...n.data, runStatus: statuses[n.id] },
      })),
    [base.nodes, statuses, selectedNodeId],
  );

  // Edge animation (S10-04): an edge is on the "active front" — and so
  // animates — while its source has succeeded but its target hasn't reached a
  // terminal status yet (data is flowing toward a node still to run). It
  // settles static once the target terminates. Derived purely from node
  // statuses; no extra socket traffic.
  const edges = React.useMemo(
    () =>
      base.edges.map((e) => {
        const active =
          statuses[e.source] === "success" && !isTerminalStatus(statuses[e.target]);
        return active
          ? {
              ...e,
              animated: true,
              style: { stroke: "rgb(245 158 11)", strokeWidth: 2 }, // amber-500
            }
          : e;
      }),
    [base.edges, statuses],
  );

  return (
    <ReactFlow
      nodes={nodes}
      edges={edges}
      nodeTypes={NODE_TYPES}
      // Read-only: omitting onNodesChange/onEdgesChange makes React Flow a
      // read-only flow; these flags belt-and-suspenders it.
      nodesDraggable={false}
      nodesConnectable={false}
      edgesFocusable={false}
      elementsSelectable={!!onSelectNode}
      onNodeClick={(_e, node) => onSelectNode?.(node.id)}
      onPaneClick={() => onSelectNode?.(null)}
      fitView
      colorMode={resolvedTheme === "light" ? "light" : "dark"}
      proOptions={{ hideAttribution: true }}
      className="bg-background"
    >
      <Background variant={BackgroundVariant.Dots} gap={16} size={1} />
      <Controls showInteractive={false} />
      <MiniMap pannable zoomable className="!bg-card" />
    </ReactFlow>
  );
}
