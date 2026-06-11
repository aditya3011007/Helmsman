"use client";

import { Handle, type NodeProps, Position } from "@xyflow/react";
import { motion, useReducedMotion } from "framer-motion";

import { getNodeDescriptor } from "@helmsman/shared-types";

import type { WorkflowRFNode } from "@/lib/editor/dag";
import { CATEGORY_STYLE, iconForType } from "@/lib/editor/node-meta";
import { cn } from "@/lib/utils";

/**
 * Live-run visual treatment per status (Sprint 10 / S10-03). Returns the
 * border/background classes overlaid on top of the category styling, or null
 * for the editor (no runStatus) / pending.
 */
function runStyle(status: string | undefined): { ring: string; dim?: boolean } | null {
  switch (status) {
    case "running":
    case "delayed":
      return { ring: "!border-amber-500 ring-2 ring-amber-500/40" };
    case "success":
      return { ring: "!border-emerald-500 ring-2 ring-emerald-500/40" };
    case "failed":
      return { ring: "!border-red-500 ring-2 ring-red-500/50" };
    case "skipped":
    case "cancelled":
      return { ring: "!border-muted-foreground/40", dim: true };
    default:
      return null; // pending / editor — leave category styling untouched
  }
}

/** Custom React Flow node — one component renders every category, coloured by it. */
export function WorkflowNode({ data, selected }: NodeProps<WorkflowRFNode>) {
  const descriptor = getNodeDescriptor(data.nodeType);
  const category = descriptor?.category ?? "action";
  const style = CATEGORY_STYLE[category];
  const Icon = iconForType(data.nodeType, category);
  const isTrigger = category === "trigger";
  const reduceMotion = useReducedMotion();

  const live = runStyle(data.runStatus);
  const isRunning = data.runStatus === "running" || data.runStatus === "delayed";

  return (
    <motion.div
      // Pulse while running (respecting reduced-motion); a small settle pop on
      // any status change makes terminal transitions legible.
      animate={
        isRunning && !reduceMotion
          ? { scale: [1, 1.04, 1], opacity: 1 }
          : { scale: 1, opacity: live?.dim ? 0.6 : 1 }
      }
      transition={
        isRunning && !reduceMotion
          ? { duration: 1.1, repeat: Infinity, ease: "easeInOut" }
          : { duration: 0.25 }
      }
      className={cn(
        "min-w-[180px] rounded-md border border-l-4 bg-card px-3 py-2 shadow-sm",
        style.ring,
        live?.ring,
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
    </motion.div>
  );
}
