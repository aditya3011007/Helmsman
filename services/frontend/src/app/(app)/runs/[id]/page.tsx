"use client";

import { useQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import Link from "next/link";
import * as React from "react";

import { PageHeader } from "@/components/shell/page-header";
import { RunCanvas } from "@/components/run/run-canvas";
import { NodeDrawer } from "@/components/run/node-drawer";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { getRun, type NodeRun } from "@/lib/api/runs";
import { isTerminalStatus, useRunStore } from "@/lib/run/store";
import { useRunSocket } from "@/lib/run/use-run-socket";
import { useReplay } from "@/lib/run/use-replay";
import { formatDuration, formatTimestamp } from "@/lib/format";
import { Play } from "lucide-react";

// Run detail with LIVE updates + per-node I/O drawer (Sprint 10). The initial
// state loads via the BFF; for a non-terminal run a WebSocket streams per-node
// + run transitions onto the canvas, and the query polls to backfill node I/O.
export default function RunDetailPage({ params }: { params: { id: string } }) {
  const [selectedNodeId, setSelectedNodeId] = React.useState<string | null>(null);

  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["run", params.id],
    queryFn: () => getRun(params.id),
    // Poll while the run is in flight to backfill per-node input/output JSON
    // (the lean live-event envelopes don't carry I/O); stop once terminal.
    // In-background polling so I/O still backfills in an unfocused tab.
    refetchInterval: (query) =>
      isTerminalStatus(query.state.data?.run.status) ? false : 2000,
    refetchIntervalInBackground: true,
  });

  // Only open the socket for a run that's still in flight.
  const live = !!data && !isTerminalStatus(data.run.status);
  useRunSocket(params.id, live);

  const liveNodes = useRunStore((s) => s.nodes);
  const liveStatus = useRunStore((s) => s.status);

  // When the WebSocket reports the run terminal (ahead of the polling query),
  // refetch once so the final per-node I/O is available immediately.
  React.useEffect(() => {
    if (liveStatus && isTerminalStatus(liveStatus)) void refetch();
  }, [liveStatus, refetch]);
  const liveError = useRunStore((s) => s.error);
  const liveFinishedAt = useRunStore((s) => s.finishedAt);
  const connection = useRunStore((s) => s.connection);
  const liveRunId = useRunStore((s) => s.runId);

  // Merge: live store wins for this run once it has data; otherwise the
  // initial query result is the source of truth (historical runs).
  const storeActive = liveRunId === params.id;
  const status = (storeActive && liveStatus) || data?.run.status || "pending";
  const error = (storeActive && liveError) || data?.run.error || null;
  const finishedAt = (storeActive && liveFinishedAt) || data?.run.finished_at || null;

  function overlay(n: NodeRun): NodeRun {
    const l = storeActive ? liveNodes[n.node_id] : undefined;
    return l ? { ...n, ...l } : n;
  }

  // node_id → current status, for the live canvas overlay.
  const statuses: Record<string, string> = {};
  for (const n of data?.node_runs ?? []) {
    statuses[overlay(n).node_id] = overlay(n).status;
  }

  // History replay (S10-06) — only offered for a finished run. While
  // replaying, its overlay statuses drive the canvas instead of the real ones.
  const { replayStatuses, isReplaying, replay } = useReplay(data?.node_runs);
  const canvasStatuses = replayStatuses ?? statuses;
  const canReplay = !live && isTerminalStatus(status);

  // The node backing the drawer — merged so its status/timing stay live.
  const selectedRaw = data?.node_runs.find((n) => n.node_id === selectedNodeId);
  const selectedNode = selectedRaw ? overlay(selectedRaw) : null;

  return (
    <div className="mx-auto w-full max-w-5xl">
      <Button asChild variant="ghost" size="sm" className="mb-2">
        <Link href="/runs">
          <ArrowLeft className="h-4 w-4" />
          Back to runs
        </Link>
      </Button>

      {isLoading ? (
        <div className="h-40 animate-pulse rounded-lg border bg-card" />
      ) : isError || !data ? (
        <Card className="p-6 text-sm text-destructive">Run not found.</Card>
      ) : (
        <>
          <PageHeader
            title="Run"
            action={
              <div className="flex items-center gap-3">
                {live ? <ConnectionDot state={connection} /> : null}
                {canReplay ? (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => void replay()}
                    disabled={isReplaying}
                  >
                    <Play className="h-4 w-4" />
                    {isReplaying ? "Replaying…" : "Replay"}
                  </Button>
                ) : null}
                <StatusBadge status={status} />
              </div>
            }
          />
          <Card className="mb-4">
            <CardContent className="grid grid-cols-2 gap-3 py-4 text-sm sm:grid-cols-4">
              <Meta label="Trigger" value={data.run.trigger_type} />
              <Meta label="Started" value={formatTimestamp(data.run.started_at)} />
              <Meta
                label="Duration"
                value={formatDuration(data.run.started_at, finishedAt)}
              />
              <Meta label="Nodes" value={String(data.node_runs.length)} />
            </CardContent>
          </Card>

          {error ? (
            <Card className="mb-4 border-destructive/40">
              <CardContent className="py-3 text-sm text-destructive">
                {error}
              </CardContent>
            </Card>
          ) : null}

          {data.dag && data.dag.nodes.length > 0 ? (
            <Card className="mb-4 h-[440px] overflow-hidden p-0">
              <RunCanvas
                dag={data.dag}
                statuses={canvasStatuses}
                selectedNodeId={selectedNodeId}
                onSelectNode={setSelectedNodeId}
              />
            </Card>
          ) : null}

          <Card className="divide-y">
            {data.node_runs.map((raw) => {
              const n = overlay(raw);
              return (
                <button
                  type="button"
                  key={n.id}
                  onClick={() => setSelectedNodeId(n.node_id)}
                  className="flex w-full items-center justify-between gap-3 px-4 py-3 text-left text-sm transition-colors hover:bg-muted/50"
                >
                  <div className="min-w-0">
                    <div className="truncate font-medium">{n.node_id}</div>
                    <div className="font-mono text-[11px] text-muted-foreground">
                      {n.node_type}
                      {n.attempt > 1 ? ` · attempt ${n.attempt}` : ""}
                      {n.error_class ? ` · ${n.error_class}` : ""}
                    </div>
                  </div>
                  <StatusBadge status={n.status} />
                </button>
              );
            })}
            {data.node_runs.length === 0 ? (
              <div className="px-4 py-6 text-center text-sm text-muted-foreground">
                No node executions recorded.
              </div>
            ) : null}
          </Card>

          <NodeDrawer node={selectedNode} onClose={() => setSelectedNodeId(null)} />
        </>
      )}
    </div>
  );
}

function Meta({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <div className="text-xs text-muted-foreground">{label}</div>
      <div className="capitalize">{value}</div>
    </div>
  );
}

function ConnectionDot({ state }: { state: string }) {
  const { dot, label } =
    state === "connected"
      ? { dot: "bg-emerald-500", label: "Live" }
      : state === "disconnected"
        ? { dot: "bg-red-500", label: "Disconnected" }
        : state === "reconnecting"
          ? { dot: "bg-amber-500 animate-pulse", label: "Reconnecting…" }
          : { dot: "bg-amber-500", label: "Connecting…" };
  return (
    <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
      <span className={`h-2 w-2 rounded-full ${dot}`} aria-hidden />
      {label}
    </span>
  );
}
