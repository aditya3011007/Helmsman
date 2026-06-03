import { Activity, Settings, Workflow } from "lucide-react";

/** Primary navigation, shared by the desktop sidebar + the mobile nav. */
export const NAV_ITEMS = [
  { href: "/workflows", label: "Workflows", icon: Workflow },
  { href: "/runs", label: "Runs", icon: Activity },
  { href: "/settings", label: "Settings", icon: Settings },
] as const;
