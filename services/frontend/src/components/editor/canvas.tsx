"use client";

import "@xyflow/react/dist/style.css";

import { useMutation } from "@tanstack/react-query";
import {
  Background,
  BackgroundVariant,
  Controls,
  MiniMap,
  ReactFlow,
  ReactFlowProvider,
  useReactFlow,
} from "@xyflow/react";
import { AlertTriangle, ArrowLeft, Play, Save } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useTheme } from "next-themes";
import * as React from "react";
import { toast } from "sonner";

import { type Dag, detectCycle } from "@helmsman/shared-types";

import { WorkflowNode } from "@/components/editor/workflow-node";
import { NodePalette, PALETTE_MIME } from "@/components/editor/node-palette";
import { ConfigPanel } from "@/components/editor/config-panel";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ApiError, runWorkflow, updateWorkflow } from "@/lib/api/workflows";
import { dagToFlow, flowToDag } from "@/lib/editor/dag";
import { useEditorStore, useSelectedNode } from "@/lib/editor/store";

// Stable refs (React Flow warns if these are recreated each render).
const NODE_TYPES = { workflow: WorkflowNode };

export function WorkflowCanvas({
  workflowId,
  name,
  dag,
}: {
  workflowId: string;
  name: string;
  dag: Dag;
}) {
  return (
    <ReactFlowProvider>
      <CanvasInner workflowId={workflowId} name={name} dag={dag} />
    </ReactFlowProvider>
  );
}

function CanvasInner({
  workflowId,
  name: initialName,
  dag,
}: {
  workflowId: string;
  name: string;
  dag: Dag;
}) {
  const { screenToFlowPosition } = useReactFlow();
  const { resolvedTheme } = useTheme();
  const router = useRouter();
  const nodes = useEditorStore((s) => s.nodes);
  const edges = useEditorStore((s) => s.edges);
  const onNodesChange = useEditorStore((s) => s.onNodesChange);
  const onEdgesChange = useEditorStore((s) => s.onEdgesChange);
  const onConnect = useEditorStore((s) => s.onConnect);
  const addNodeOfType = useEditorStore((s) => s.addNodeOfType);
  const select = useEditorStore((s) => s.select);
  const load = useEditorStore((s) => s.load);
  const markSaved = useEditorStore((s) => s.markSaved);
  const dirty = useEditorStore((s) => s.dirty);
  const selected = useSelectedNode();

  const [name, setName] = React.useState(initialName);

  // Hydrate the store once from the loaded workflow.
  const loaded = React.useRef(false);
  React.useEffect(() => {
    if (loaded.current) return;
    loaded.current = true;
    const flow = dagToFlow(dag);
    load(flow.nodes, flow.edges);
  }, [dag, load]);

  // Client-side cycle detection (the server validator remains authoritative).
  const cycle = React.useMemo(() => {
    const result = detectCycle(flowToDag(nodes, edges));
    return result.hasCycle ? result.cycle : null;
  }, [nodes, edges]);

  const save = useMutation({
    mutationFn: () => updateWorkflow(workflowId, name, flowToDag(nodes, edges)),
    onSuccess: () => {
      markSaved();
      toast.success("Workflow saved");
    },
    onError: (err) => {
      if (err instanceof ApiError && err.validation?.length) {
        const first = err.validation[0];
        toast.error(`Invalid workflow: ${first.message}`);
      } else {
        toast.error(err instanceof Error ? err.message : "Save failed");
      }
    },
  });

  // Manual run: triggers the latest SAVED version, then opens the live run
  // view. Disabled while there are unsaved changes (you run what's saved).
  const run = useMutation({
    mutationFn: () => runWorkflow(workflowId),
    onSuccess: ({ run_id }) => {
      toast.success("Run started");
      router.push(`/runs/${run_id}`);
    },
    onError: (err) =>
      toast.error(err instanceof Error ? err.message : "Failed to start run"),
  });

  const onDrop = React.useCallback(
    (e: React.DragEvent) => {
      e.preventDefault();
      const type = e.dataTransfer.getData(PALETTE_MIME);
      if (!type) return;
      const position = screenToFlowPosition({ x: e.clientX, y: e.clientY });
      addNodeOfType(type, position);
    },
    [screenToFlowPosition, addNodeOfType],
  );

  return (
    <div className="-m-6 flex h-[calc(100vh-3.5rem)] flex-col overflow-hidden">
      {/* Toolbar */}
      <div className="flex items-center gap-3 border-b bg-background px-4 py-2">
        <Button asChild variant="ghost" size="icon" aria-label="Back to workflows">
          <Link href="/workflows">
            <ArrowLeft className="h-4 w-4" />
          </Link>
        </Button>
        <Input
          value={name}
          onChange={(e) => setName(e.target.value)}
          className="h-9 max-w-xs font-medium"
          aria-label="Workflow name"
        />
        {dirty ? (
          <span className="text-xs text-muted-foreground">Unsaved changes</span>
        ) : (
          <span className="text-xs text-muted-foreground">Saved</span>
        )}
        <div className="ml-auto flex items-center gap-2">
          <Button
            size="sm"
            variant="outline"
            onClick={() => run.mutate()}
            disabled={run.isPending || dirty || cycle !== null}
            title={
              dirty
                ? "Save your changes before running"
                : cycle
                  ? "Resolve the cycle before running"
                  : "Run this workflow"
            }
          >
            <Play className="h-4 w-4" />
            {run.isPending ? "Starting…" : "Run"}
          </Button>
          <Button
            size="sm"
            onClick={() => save.mutate()}
            disabled={save.isPending || cycle !== null}
          >
            <Save className="h-4 w-4" />
            {save.isPending ? "Saving…" : "Save"}
          </Button>
        </div>
      </div>

      {/* Cycle warning */}
      {cycle ? (
        <div className="flex items-center gap-2 border-b bg-destructive/10 px-4 py-2 text-sm text-destructive">
          <AlertTriangle className="h-4 w-4 shrink-0" />
          <span>
            This workflow has a cycle ({cycle.join(" → ")}). Remove the looping
            edge to save — workflows must be acyclic.
          </span>
        </div>
      ) : null}

      {/* Body: palette · canvas · config panel */}
      <div className="flex min-h-0 flex-1">
        <NodePalette />
        <div
          className="relative flex-1"
          onDrop={onDrop}
          onDragOver={(e) => {
            e.preventDefault();
            e.dataTransfer.dropEffect = "move";
          }}
        >
          <ReactFlow
            nodes={nodes}
            edges={edges}
            nodeTypes={NODE_TYPES}
            onNodesChange={onNodesChange}
            onEdgesChange={onEdgesChange}
            onConnect={onConnect}
            onNodeClick={(_e, node) => select(node.id)}
            onPaneClick={() => select(null)}
            fitView
            colorMode={resolvedTheme === "light" ? "light" : "dark"}
            proOptions={{ hideAttribution: true }}
            className="bg-background"
          >
            <Background variant={BackgroundVariant.Dots} gap={16} size={1} />
            <Controls />
            <MiniMap pannable zoomable className="!bg-card" />
          </ReactFlow>
        </div>
        {selected ? <ConfigPanel node={selected} /> : null}
      </div>
    </div>
  );
}
