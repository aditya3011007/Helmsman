"use client";

import { Handle, type NodeProps, Position } from "@xyflow/react";

import { getNodeDescriptor } from "@helmsman/shared-types";

import type { WorkflowRFNode } from "@/lib/editor/dag";
import { CATEGORY_STYLE, iconForType } from "@/lib/editor/node-meta";
import { cn } from "@/lib/utils";

/** Custom React Flow node — one component renders every category, coloured by it. */
export function WorkflowNode({ data, selected }: NodeProps<WorkflowRFNode>) {
  const descriptor = getNodeDescriptor(data.nodeType);
  const category = descriptor?.category ?? "action";
  const style = CATEGORY_STYLE[category];
  const Icon = iconForType(data.nodeType, category);
  const isTrigger = category === "trigger";

  return (
    <div
      className={cn(
        "min-w-[180px] rounded-md border border-l-4 bg-card px-3 py-2 shadow-sm transition-shadow",
        style.ring,
        selected && "ring-2 ring-ring",
      )}
    >
      {!isTrigger ? (
        <Handle
          type="target"
          position={Position.Left}
          className="!h-2.5 !w-2.5 !border-2 !bg-background"
        />
      ) : null}

      <div className="flex items-center gap-2">
        <Icon className={cn("h-4 w-4 shrink-0", style.text)} aria-hidden />
        <div className="text-sm font-medium leading-tight">
          {descriptor?.label ?? data.nodeType}
        </div>
      </div>
      <div className="mt-0.5 font-mono text-[10px] text-muted-foreground">
        {data.nodeType}
      </div>

      <Handle
        type="source"
        position={Position.Right}
        className="!h-2.5 !w-2.5 !border-2 !bg-background"
      />
    </div>
  );
}
