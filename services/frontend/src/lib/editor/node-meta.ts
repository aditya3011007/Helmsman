import {
  Bot,
  Clock,
  GitBranch,
  Globe,
  type LucideIcon,
  Play,
  Shuffle,
  Sparkles,
  Tags,
  Webhook,
  Wrench,
} from "lucide-react";

import type { NodeCategory } from "@helmsman/shared-types";

/** Tailwind accent classes per node category (CSS vars from globals.css). */
export const CATEGORY_STYLE: Record<
  NodeCategory,
  { ring: string; text: string; dot: string; chip: string }
> = {
  trigger: {
    ring: "border-l-[hsl(var(--node-trigger))]",
    text: "text-[hsl(var(--node-trigger))]",
    dot: "bg-[hsl(var(--node-trigger))]",
    chip: "bg-[hsl(var(--node-trigger))]/10 text-[hsl(var(--node-trigger))]",
  },
  action: {
    ring: "border-l-[hsl(var(--node-action))]",
    text: "text-[hsl(var(--node-action))]",
    dot: "bg-[hsl(var(--node-action))]",
    chip: "bg-[hsl(var(--node-action))]/10 text-[hsl(var(--node-action))]",
  },
  logic: {
    ring: "border-l-[hsl(var(--node-logic))]",
    text: "text-[hsl(var(--node-logic))]",
    dot: "bg-[hsl(var(--node-logic))]",
    chip: "bg-[hsl(var(--node-logic))]/10 text-[hsl(var(--node-logic))]",
  },
  ai: {
    ring: "border-l-[hsl(var(--node-ai))]",
    text: "text-[hsl(var(--node-ai))]",
    dot: "bg-[hsl(var(--node-ai))]",
    chip: "bg-[hsl(var(--node-ai))]/10 text-[hsl(var(--node-ai))]",
  },
};

/** Per-node-type icon. Falls back by category. */
const TYPE_ICON: Record<string, LucideIcon> = {
  "trigger.manual": Play,
  "trigger.webhook": Webhook,
  "action.http": Globe,
  "action.transform": Shuffle,
  "action.delay": Clock,
  "logic.branch": GitBranch,
  "ai.summarize": Sparkles,
  "ai.classify": Tags,
  "ai.extract": Wrench,
  "ai.generate": Bot,
};

const CATEGORY_ICON: Record<NodeCategory, LucideIcon> = {
  trigger: Play,
  action: Wrench,
  logic: GitBranch,
  ai: Sparkles,
};

export function iconForType(type: string, category: NodeCategory): LucideIcon {
  return TYPE_ICON[type] ?? CATEGORY_ICON[category];
}
