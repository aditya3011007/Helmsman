"use client";

import { Trash2, X } from "lucide-react";
import * as React from "react";

import { getNodeDescriptor } from "@helmsman/shared-types";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import type { WorkflowRFNode } from "@/lib/editor/dag";
import { useEditorStore } from "@/lib/editor/store";
import { type FormField, zodToFormFields } from "@/lib/editor/zod-form";

/** Right side-panel: a form for the selected node, generated from its zod schema. */
export function ConfigPanel({ node }: { node: WorkflowRFNode }) {
  const updateConfig = useEditorStore((s) => s.updateConfig);
  const deleteNode = useEditorStore((s) => s.deleteNode);
  const select = useEditorStore((s) => s.select);

  const descriptor = getNodeDescriptor(node.data.nodeType);
  const fields = descriptor ? zodToFormFields(descriptor.configSchema) : null;
  const config = node.data.config;

  function setField(name: string, value: unknown) {
    updateConfig(node.id, { ...config, [name]: value });
  }

  return (
    <aside className="flex w-80 shrink-0 flex-col overflow-y-auto border-l bg-card">
      <div className="flex items-center justify-between border-b px-4 py-3">
        <div>
          <h2 className="text-sm font-semibold">
            {descriptor?.label ?? node.data.nodeType}
          </h2>
          <p className="font-mono text-[10px] text-muted-foreground">{node.id}</p>
        </div>
        <Button variant="ghost" size="icon" onClick={() => select(null)} aria-label="Close panel">
          <X className="h-4 w-4" />
        </Button>
      </div>

      <div className="flex flex-1 flex-col gap-4 p-4">
        {fields === null ? (
          <RawJsonField
            label="config"
            value={config}
            onChange={(v) => updateConfig(node.id, v as Record<string, unknown>)}
          />
        ) : fields.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            This node has no configuration.
          </p>
        ) : (
          fields.map((field) => (
            <FieldInput
              key={field.name}
              field={field}
              value={config[field.name]}
              onChange={(v) => setField(field.name, v)}
            />
          ))
        )}
      </div>

      <div className="border-t p-4">
        <Button
          variant="destructive"
          size="sm"
          className="w-full"
          onClick={() => deleteNode(node.id)}
        >
          <Trash2 className="h-4 w-4" />
          Delete node
        </Button>
      </div>
    </aside>
  );
}

function FieldInput({
  field,
  value,
  onChange,
}: {
  field: FormField;
  value: unknown;
  onChange: (v: unknown) => void;
}) {
  const label = (
    <Label htmlFor={field.name} className="flex items-center gap-1">
      {field.name}
      {field.required ? <span className="text-destructive">*</span> : null}
    </Label>
  );

  if (field.kind === "json") {
    return <RawJsonField label={field.name} value={value} onChange={onChange} />;
  }

  if (field.kind === "string-array") {
    const arr = Array.isArray(value) ? (value as string[]) : [];
    return (
      <div className="flex flex-col gap-1.5">
        {label}
        <Textarea
          id={field.name}
          value={arr.join("\n")}
          placeholder="One value per line"
          onChange={(e) =>
            onChange(
              e.target.value
                .split("\n")
                .map((s) => s.trim())
                .filter(Boolean),
            )
          }
        />
        <p className="text-[11px] text-muted-foreground">One value per line.</p>
      </div>
    );
  }

  if (field.kind === "select") {
    return (
      <div className="flex flex-col gap-1.5">
        {label}
        <select
          id={field.name}
          value={(value as string) ?? field.defaultValue ?? ""}
          onChange={(e) => onChange(e.target.value)}
          className="h-10 rounded-md border border-input bg-background px-3 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {(field.options ?? []).map((opt) => (
            <option key={opt} value={opt}>
              {opt}
            </option>
          ))}
        </select>
      </div>
    );
  }

  if (field.kind === "number") {
    return (
      <div className="flex flex-col gap-1.5">
        {label}
        <Input
          id={field.name}
          type="number"
          value={value === undefined || value === null ? "" : String(value)}
          onChange={(e) =>
            onChange(e.target.value === "" ? undefined : Number(e.target.value))
          }
        />
      </div>
    );
  }

  if (field.kind === "textarea") {
    return (
      <div className="flex flex-col gap-1.5">
        {label}
        <Textarea
          id={field.name}
          value={(value as string) ?? ""}
          onChange={(e) => onChange(e.target.value)}
        />
        {field.name === "prompt" || field.name === "input" ? (
          <p className="text-[11px] text-muted-foreground">
            Templates like <code>{"{{nodeId.field}}"}</code> reference upstream outputs.
          </p>
        ) : null}
      </div>
    );
  }

  // text
  return (
    <div className="flex flex-col gap-1.5">
      {label}
      <Input
        id={field.name}
        value={(value as string) ?? ""}
        onChange={(e) => onChange(e.target.value)}
      />
    </div>
  );
}

/** A JSON-valued field edited as text, parsed on change with an inline error. */
function RawJsonField({
  label,
  value,
  onChange,
}: {
  label: string;
  value: unknown;
  onChange: (v: unknown) => void;
}) {
  const [text, setText] = React.useState(() =>
    value === undefined ? "" : JSON.stringify(value, null, 2),
  );
  const [error, setError] = React.useState<string | null>(null);

  // Re-sync when switching to a different node.
  const initial = React.useRef(value);
  React.useEffect(() => {
    if (initial.current !== value) {
      initial.current = value;
      setText(value === undefined ? "" : JSON.stringify(value, null, 2));
      setError(null);
    }
  }, [value]);

  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={`json-${label}`}>{label}</Label>
      <Textarea
        id={`json-${label}`}
        value={text}
        spellCheck={false}
        className="font-mono text-xs"
        onChange={(e) => {
          const next = e.target.value;
          setText(next);
          if (next.trim() === "") {
            setError(null);
            onChange(undefined);
            return;
          }
          try {
            onChange(JSON.parse(next));
            setError(null);
          } catch {
            setError("Invalid JSON");
          }
        }}
      />
      {error ? <p className="text-[11px] text-destructive">{error}</p> : null}
    </div>
  );
}
