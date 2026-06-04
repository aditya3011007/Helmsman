"use client";

import { useQuery } from "@tanstack/react-query";
import { Activity } from "lucide-react";
import Link from "next/link";

import { PageHeader } from "@/components/shell/page-header";
import { StatusBadge } from "@/components/status-badge";
import { Card } from "@/components/ui/card";
import { listRuns } from "@/lib/api/runs";
import { formatDuration, formatTimestamp } from "@/lib/format";

export default function RunsPage() {
  const { data, isLoading, isError } = useQuery({
    queryKey: ["runs"],
    queryFn: listRuns,
    refetchInterval: 5000, // runs change as the engine/worker progresses
  });

  return (
    <div className="mx-auto w-full max-w-4xl">
      <PageHeader title="Runs" description="Execution history across your workflows." />

      {isLoading ? (
        <div className="flex flex-col gap-2">
          {[0, 1, 2].map((i) => (
            <div key={i} className="h-14 animate-pulse rounded-lg border bg-card" />
          ))}
        </div>
      ) : isError ? (
        <Card className="p-6 text-sm text-destructive">Couldn&apos;t load runs.</Card>
      ) : data && data.length > 0 ? (
        <Card className="divide-y">
          <div className="grid grid-cols-12 gap-2 px-4 py-2 text-xs font-medium text-muted-foreground">
            <div className="col-span-4">Workflow</div>
            <div className="col-span-2">Status</div>
            <div className="col-span-2">Trigger</div>
            <div className="col-span-2">Started</div>
            <div className="col-span-2">Duration</div>
          </div>
          {data.map((run) => (
            <Link
              key={run.id}
              href={`/runs/${run.id}`}
              className="grid grid-cols-12 items-center gap-2 px-4 py-3 text-sm hover:bg-accent/40"
            >
              <div className="col-span-4 truncate font-medium">{run.workflow_name}</div>
              <div className="col-span-2">
                <StatusBadge status={run.status} />
              </div>
              <div className="col-span-2 capitalize text-muted-foreground">
                {run.trigger_type}
              </div>
              <div className="col-span-2 text-muted-foreground">
                {formatTimestamp(run.started_at)}
              </div>
              <div className="col-span-2 text-muted-foreground">
                {formatDuration(run.started_at, run.finished_at)}
              </div>
            </Link>
          ))}
        </Card>
      ) : (
        <Card className="flex flex-col items-center gap-3 p-10 text-center">
          <Activity className="h-8 w-8 text-muted-foreground" />
          <div>
            <p className="font-medium">No runs yet</p>
            <p className="text-sm text-muted-foreground">
              A run appears here each time a workflow is triggered by a webhook or
              cron schedule. Triggering a run by hand arrives with the
              live-execution view.
            </p>
          </div>
        </Card>
      )}
    </div>
  );
}
