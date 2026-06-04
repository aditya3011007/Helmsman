"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Pencil, Plus, Trash2, Workflow as WorkflowIcon } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";

import type { Dag } from "@helmsman/shared-types";

import { PageHeader } from "@/components/shell/page-header";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  type WorkflowSummary,
  createWorkflow,
  deleteWorkflow,
  getWorkflow,
  listWorkflows,
  updateWorkflow,
} from "@/lib/api/workflows";
import { formatTimestamp } from "@/lib/format";

// A new workflow starts with a single manual trigger (a valid, runnable DAG).
const SEED_DAG: Dag = {
  nodes: [{ id: "n_start", type: "trigger.manual", position: { x: 80, y: 80 }, config: {} }],
  edges: [],
} as Dag;

export default function WorkflowsPage() {
  const qc = useQueryClient();
  const router = useRouter();
  const { data, isLoading, isError } = useQuery({
    queryKey: ["workflows"],
    queryFn: listWorkflows,
  });

  const [createOpen, setCreateOpen] = React.useState(false);
  const [renaming, setRenaming] = React.useState<WorkflowSummary | null>(null);

  const create = useMutation({
    mutationFn: (name: string) => createWorkflow(name, SEED_DAG),
    onSuccess: (w) => {
      setCreateOpen(false);
      toast.success("Workflow created");
      router.push(`/workflows/${w.id}/edit`);
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Create failed"),
  });

  const rename = useMutation({
    mutationFn: async ({ wf, name }: { wf: WorkflowSummary; name: string }) => {
      // Rename preserves the DAG → fetch latest, PUT with the new name.
      const detail = await getWorkflow(wf.id);
      await updateWorkflow(wf.id, name, detail.version?.dag_json ?? SEED_DAG);
    },
    onSuccess: () => {
      setRenaming(null);
      toast.success("Renamed");
      qc.invalidateQueries({ queryKey: ["workflows"] });
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Rename failed"),
  });

  const remove = useMutation({
    mutationFn: (id: string) => deleteWorkflow(id),
    onSuccess: () => {
      toast.success("Workflow deleted");
      qc.invalidateQueries({ queryKey: ["workflows"] });
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Delete failed"),
  });

  return (
    <div className="mx-auto w-full max-w-4xl">
      <PageHeader
        title="Workflows"
        description="Build and manage your automation workflows."
        action={
          <Button onClick={() => setCreateOpen(true)}>
            <Plus className="h-4 w-4" />
            New workflow
          </Button>
        }
      />

      {isLoading ? (
        <div className="flex flex-col gap-2">
          {[0, 1, 2].map((i) => (
            <div key={i} className="h-16 animate-pulse rounded-lg border bg-card" />
          ))}
        </div>
      ) : isError ? (
        <Card className="p-6 text-sm text-destructive">
          Couldn&apos;t load workflows. Check that the gateway is reachable.
        </Card>
      ) : data && data.length > 0 ? (
        <div className="flex flex-col gap-2">
          {data.map((wf) => (
            <Card key={wf.id} className="flex items-center justify-between gap-4 p-4">
              <Link
                href={`/workflows/${wf.id}/edit`}
                className="flex min-w-0 items-center gap-3"
              >
                <WorkflowIcon className="h-5 w-5 shrink-0 text-primary" />
                <div className="min-w-0">
                  <div className="truncate font-medium">{wf.name}</div>
                  <div className="text-xs text-muted-foreground">
                    v{wf.current_version} · updated {formatTimestamp(wf.updated_at)}
                  </div>
                </div>
              </Link>
              <div className="flex shrink-0 items-center gap-1">
                <Button
                  variant="ghost"
                  size="icon"
                  aria-label="Rename"
                  onClick={() => setRenaming(wf)}
                >
                  <Pencil className="h-4 w-4" />
                </Button>
                <Button
                  variant="ghost"
                  size="icon"
                  aria-label="Delete"
                  onClick={() => {
                    if (confirm(`Delete "${wf.name}"? This cannot be undone.`)) {
                      remove.mutate(wf.id);
                    }
                  }}
                >
                  <Trash2 className="h-4 w-4 text-destructive" />
                </Button>
              </div>
            </Card>
          ))}
        </div>
      ) : (
        <Card className="flex flex-col items-center gap-3 p-10 text-center">
          <WorkflowIcon className="h-8 w-8 text-muted-foreground" />
          <div>
            <p className="font-medium">No workflows yet</p>
            <p className="text-sm text-muted-foreground">
              Create your first workflow to start building.
            </p>
          </div>
          <Button onClick={() => setCreateOpen(true)}>
            <Plus className="h-4 w-4" />
            New workflow
          </Button>
        </Card>
      )}

      <NameDialog
        open={createOpen}
        title="New workflow"
        defaultValue="Untitled workflow"
        submitting={create.isPending}
        onClose={() => setCreateOpen(false)}
        onSubmit={(name) => create.mutate(name)}
      />
      <NameDialog
        open={renaming !== null}
        title="Rename workflow"
        defaultValue={renaming?.name ?? ""}
        submitting={rename.isPending}
        onClose={() => setRenaming(null)}
        onSubmit={(name) => renaming && rename.mutate({ wf: renaming, name })}
      />
    </div>
  );
}

function NameDialog({
  open,
  title,
  defaultValue,
  submitting,
  onClose,
  onSubmit,
}: {
  open: boolean;
  title: string;
  defaultValue: string;
  submitting: boolean;
  onClose: () => void;
  onSubmit: (name: string) => void;
}) {
  const [name, setName] = React.useState(defaultValue);
  React.useEffect(() => {
    if (open) setName(defaultValue);
  }, [open, defaultValue]);

  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
        </DialogHeader>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (name.trim()) onSubmit(name.trim());
          }}
          className="flex flex-col gap-4"
        >
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="wf-name">Name</Label>
            <Input
              id="wf-name"
              value={name}
              autoFocus
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div className="flex justify-end gap-2">
            <Button type="button" variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={submitting || !name.trim()}>
              {submitting ? "Saving…" : "Save"}
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}
