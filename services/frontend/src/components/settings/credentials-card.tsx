"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { KeyRound, Plus, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  createCredential,
  deleteCredential,
  listCredentials,
} from "@/lib/api/credentials";

/**
 * Settings → Credentials (Sprint 11 / S11-04). Encrypted secret storage
 * (AES-256-GCM at rest). The value is write-only — the server never returns
 * it, so the list shows metadata only.
 */
export function CredentialsCard() {
  const qc = useQueryClient();
  const [open, setOpen] = React.useState(false);

  const { data: credentials, isLoading } = useQuery({
    queryKey: ["credentials"],
    queryFn: listCredentials,
  });

  const del = useMutation({
    mutationFn: deleteCredential,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["credentials"] });
      toast.success("Credential deleted");
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Delete failed"),
  });

  return (
    <Card>
      <CardHeader className="flex-row items-center justify-between space-y-0">
        <div>
          <CardTitle className="text-lg">Credentials</CardTitle>
          <CardDescription>
            Encrypted (AES-256-GCM) secrets for HTTP nodes. Values are
            write-only — never shown again after saving.
          </CardDescription>
        </div>
        <Button size="sm" onClick={() => setOpen(true)}>
          <Plus className="h-4 w-4" />
          Add
        </Button>
      </CardHeader>
      <CardContent className="text-sm">
        {isLoading ? (
          <div className="h-10 animate-pulse rounded bg-muted" />
        ) : !credentials || credentials.length === 0 ? (
          <p className="text-muted-foreground">No credentials yet.</p>
        ) : (
          <ul className="divide-y">
            {credentials.map((c) => (
              <li key={c.id} className="flex items-center justify-between gap-3 py-2">
                <div className="flex min-w-0 items-center gap-2">
                  <KeyRound className="h-4 w-4 shrink-0 text-muted-foreground" />
                  <span className="truncate font-medium">{c.name}</span>
                  <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">
                    {c.type}
                  </span>
                </div>
                <Button
                  variant="ghost"
                  size="icon"
                  aria-label={`Delete ${c.name}`}
                  disabled={del.isPending}
                  onClick={() => del.mutate(c.id)}
                >
                  <Trash2 className="h-4 w-4" />
                </Button>
              </li>
            ))}
          </ul>
        )}
      </CardContent>

      <CreateCredentialDialog open={open} onClose={() => setOpen(false)} />
    </Card>
  );
}

function CreateCredentialDialog({
  open,
  onClose,
}: {
  open: boolean;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [name, setName] = React.useState("");
  const [type, setType] = React.useState("bearer");
  const [value, setValue] = React.useState("");

  const create = useMutation({
    mutationFn: () => createCredential({ name, type, value }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["credentials"] });
      toast.success("Credential saved");
      setName("");
      setValue("");
      setType("bearer");
      onClose();
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Save failed"),
  });

  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Add credential</DialogTitle>
          <DialogDescription>
            The value is encrypted at rest and never shown again.
          </DialogDescription>
        </DialogHeader>
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (name && value) create.mutate();
          }}
        >
          <div className="space-y-1">
            <Label htmlFor="cred-name">Name</Label>
            <Input id="cred-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="my-api-key" />
          </div>
          <div className="space-y-1">
            <Label htmlFor="cred-type">Type</Label>
            <select
              id="cred-type"
              value={type}
              onChange={(e) => setType(e.target.value)}
              className="h-9 w-full rounded-md border bg-background px-3 text-sm"
            >
              <option value="bearer">bearer (Authorization: Bearer …)</option>
              <option value="header">header (Authorization: …)</option>
            </select>
          </div>
          <div className="space-y-1">
            <Label htmlFor="cred-value">Value</Label>
            <Input
              id="cred-value"
              type="password"
              value={value}
              onChange={(e) => setValue(e.target.value)}
              placeholder="secret value"
            />
          </div>
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={create.isPending || !name || !value}>
              {create.isPending ? "Saving…" : "Save"}
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}
