import { cn } from "@/lib/utils";

const STYLES: Record<string, string> = {
  success: "bg-emerald-500/15 text-emerald-500",
  failed: "bg-destructive/15 text-destructive",
  running: "bg-blue-500/15 text-blue-500",
  cancelling: "bg-amber-500/15 text-amber-500",
  cancelled: "bg-muted text-muted-foreground",
  pending: "bg-muted text-muted-foreground",
  delayed: "bg-amber-500/15 text-amber-500",
  skipped: "bg-muted text-muted-foreground",
};

/** Status pill used in the runs list + run detail (run + node statuses). */
export function StatusBadge({ status }: { status: string }) {
  return (
    <span
      className={cn(
        "inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium capitalize",
        STYLES[status] ?? "bg-muted text-muted-foreground",
      )}
    >
      {status}
    </span>
  );
}
