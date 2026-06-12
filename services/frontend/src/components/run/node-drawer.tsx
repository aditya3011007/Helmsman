"use client";

import { AnimatePresence, motion } from "framer-motion";
import { X } from "lucide-react";

import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import type { NodeRun } from "@/lib/api/runs";
import { formatDuration, formatTimestamp } from "@/lib/format";

/**
 * Run-detail drawer (Sprint 10 / S10-05). A right slide-over showing the
 * selected node's status, timing, attempts, and real input/output JSON.
 * Status/timing reflect live updates (the node is merged with the run store
 * upstream); the I/O comes from GET /runs/:id (refetched while the run runs).
 */
export function NodeDrawer({
  node,
  onClose,
}: {
  node: NodeRun | null;
  onClose: () => void;
}) {
  return (
    <AnimatePresence>
      {node ? (
        <>
          {/* Click-away backdrop. */}
          <motion.div
            className="fixed inset-0 z-40 bg-black/30"
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            onClick={onClose}
            aria-hidden
          />
          <motion.aside
            className="fixed right-0 top-0 z-50 flex h-full w-full max-w-md flex-col border-l bg-background shadow-xl"
            initial={{ x: "100%" }}
            animate={{ x: 0 }}
            exit={{ x: "100%" }}
            transition={{ type: "tween", duration: 0.2 }}
            role="dialog"
            aria-label={`Node ${node.node_id} details`}
          >
            <div className="flex items-start justify-between gap-3 border-b px-4 py-3">
              <div className="min-w-0">
                <div className="truncate text-sm font-semibold">{node.node_id}</div>
                <div className="font-mono text-[11px] text-muted-foreground">
                  {node.node_type}
                </div>
              </div>
              <div className="flex items-center gap-2">
                <StatusBadge status={node.status} />
                <Button variant="ghost" size="icon" onClick={onClose} aria-label="Close">
                  <X className="h-4 w-4" />
                </Button>
              </div>
            </div>

            <div className="flex-1 space-y-4 overflow-y-auto px-4 py-4">
              <dl className="grid grid-cols-3 gap-3 text-sm">
                <Meta label="Attempt" value={String(node.attempt)} />
                <Meta label="Started" value={formatTimestamp(node.started_at)} />
                <Meta
                  label="Duration"
                  value={formatDuration(node.started_at, node.finished_at)}
                />
              </dl>

              {node.error ? (
                <div className="rounded-md border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm text-destructive">
                  <div className="font-medium">
                    Error{node.error_class ? ` · ${node.error_class}` : ""}
                  </div>
                  <div className="mt-1 whitespace-pre-wrap break-words font-mono text-xs">
                    {node.error}
                  </div>
                </div>
              ) : null}

              <JsonBlock label="Input" value={node.input_json} defaultOpen />
              <JsonBlock label="Output" value={node.output_json} defaultOpen />
            </div>
          </motion.aside>
        </>
      ) : null}
    </AnimatePresence>
  );
}

function Meta({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="capitalize">{value}</dd>
    </div>
  );
}

/** Collapsible, pretty-printed, scroll-capped JSON section. */
function JsonBlock({
  label,
  value,
  defaultOpen,
}: {
  label: string;
  value: unknown;
  defaultOpen?: boolean;
}) {
  const empty = value === null || value === undefined;
  return (
    <details open={defaultOpen} className="rounded-md border">
      <summary className="cursor-pointer select-none px-3 py-2 text-sm font-medium">
        {label}
      </summary>
      {empty ? (
        <div className="px-3 pb-3 text-xs text-muted-foreground">— none —</div>
      ) : (
        <pre className="max-h-64 overflow-auto px-3 pb-3 font-mono text-[11px] leading-relaxed">
          {JSON.stringify(value, null, 2)}
        </pre>
      )}
    </details>
  );
}
