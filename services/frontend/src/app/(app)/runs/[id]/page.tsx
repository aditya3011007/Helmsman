"use client";

import { useQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import Link from "next/link";

import { PageHeader } from "@/components/shell/page-header";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { getRun } from "@/lib/api/runs";
import { formatDuration, formatTimestamp } from "@/lib/format";

// Basic run detail (status + per-node status list). Per-node input/output
// inspection + live updates land with the live-execution view (Sprint 10).
export default function RunDetailPage({ params }: { params: { id: string } }) {
  const { data, isLoading, isError } = useQuery({
    queryKey: ["run", params.id],
    queryFn: () => getRun(params.id),
    refetchInterval: 3000,
  });

  return (
    <div className="mx-auto w-full max-w-3xl">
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
            action={<StatusBadge status={data.run.status} />}
          />
          <Card className="mb-4">
            <CardContent className="grid grid-cols-2 gap-3 py-4 text-sm sm:grid-cols-4">
              <Meta label="Trigger" value={data.run.trigger_type} />
              <Meta label="Started" value={formatTimestamp(data.run.started_at)} />
              <Meta
                label="Duration"
                value={formatDuration(data.run.started_at, data.run.finished_at)}
              />
              <Meta label="Nodes" value={String(data.node_runs.length)} />
            </CardContent>
          </Card>

          {data.run.error ? (
            <Card className="mb-4 border-destructive/40">
              <CardContent className="py-3 text-sm text-destructive">
                {data.run.error}
              </CardContent>
            </Card>
          ) : null}

          <Card className="divide-y">
            {data.node_runs.map((n) => (
              <div
                key={n.id}
                className="flex items-center justify-between gap-3 px-4 py-3 text-sm"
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
              </div>
            ))}
            {data.node_runs.length === 0 ? (
              <div className="px-4 py-6 text-center text-sm text-muted-foreground">
                No node executions recorded.
              </div>
            ) : null}
          </Card>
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
