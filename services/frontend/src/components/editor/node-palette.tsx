"use client";

import { NODE_TYPES, type NodeCategory } from "@helmsman/shared-types";

import { CATEGORY_STYLE, iconForType } from "@/lib/editor/node-meta";
import { cn } from "@/lib/utils";

export const PALETTE_MIME = "application/helmsman-node-type";

const CATEGORY_ORDER: NodeCategory[] = ["trigger", "action", "logic", "ai"];
const CATEGORY_LABEL: Record<NodeCategory, string> = {
  trigger: "Triggers",
  action: "Actions",
  logic: "Logic",
  ai: "AI",
};

/** Left palette — generated entirely from the shared-types registry. */
export function NodePalette() {
  return (
    <aside className="flex w-56 shrink-0 flex-col gap-4 overflow-y-auto border-r bg-card p-3">
      <p className="px-1 text-xs font-medium text-muted-foreground">
        Drag a node onto the canvas
      </p>
      {CATEGORY_ORDER.map((category) => {
        const items = NODE_TYPES.filter((d) => d.category === category);
        if (items.length === 0) return null;
        return (
          <div key={category} className="flex flex-col gap-1.5">
            <h3 className="px-1 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
              {CATEGORY_LABEL[category]}
            </h3>
            {items.map((d) => {
              const Icon = iconForType(d.type, category);
              const style = CATEGORY_STYLE[category];
              return (
                <div
                  key={d.type}
                  draggable
                  onDragStart={(e) => {
                    e.dataTransfer.setData(PALETTE_MIME, d.type);
                    e.dataTransfer.effectAllowed = "move";
                  }}
                  className={cn(
                    "flex cursor-grab items-center gap-2 rounded-md border border-l-4 bg-background px-2 py-1.5 text-sm active:cursor-grabbing hover:bg-accent/50",
                    style.ring,
                  )}
                  title={d.type}
                >
                  <Icon className={cn("h-4 w-4 shrink-0", style.text)} aria-hidden />
                  <span className="truncate">{d.label}</span>
                </div>
              );
            })}
          </div>
        );
      })}
    </aside>
  );
}
