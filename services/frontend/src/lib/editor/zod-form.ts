import { z } from "zod";

/**
 * Derive a flat form description from a node type's zod `configSchema`, so the
 * editor's config side-panel is generated from shared-types (the registry stays
 * the single source of truth — adding a node type needs no frontend change).
 *
 * Handles the field shapes the registry actually uses: string (→ text/textarea),
 * number, enum (→ select), string-array, and record/unknown (→ JSON). The
 * advanced per-node `retry` override is intentionally skipped in the basic form.
 * A schema that isn't a plain object falls back to a raw JSON editor (kind: json
 * with name "" handled by the caller).
 */

export type FieldKind = "text" | "textarea" | "number" | "select" | "string-array" | "json";

export interface FormField {
  name: string;
  kind: FieldKind;
  required: boolean;
  options?: string[];
  defaultValue?: unknown;
}

const LONG_TEXT = new Set(["prompt", "input", "condition", "body"]);
const JSON_FIELDS = new Set(["mapping", "schema", "headers", "body"]);
const SKIP = new Set(["retry"]);

type ZodDef = { typeName?: string; innerType?: z.ZodTypeAny; values?: unknown };

function def(schema: z.ZodTypeAny): ZodDef {
  return (schema as unknown as { _def: ZodDef })._def;
}

/** Strip Optional/Default wrappers, tracking whether the field is required. */
function unwrap(schema: z.ZodTypeAny): {
  inner: z.ZodTypeAny;
  required: boolean;
  defaultValue?: unknown;
} {
  let s = schema;
  let required = true;
  let defaultValue: unknown;
  // Bounded loop — zod wrappers don't nest deeply here.
  for (let i = 0; i < 8; i++) {
    const tn = def(s).typeName;
    if (tn === "ZodOptional") {
      required = false;
      s = def(s).innerType as z.ZodTypeAny;
    } else if (tn === "ZodDefault") {
      required = false;
      const dv = (def(s) as unknown as { defaultValue?: () => unknown }).defaultValue;
      if (typeof dv === "function") defaultValue = dv();
      s = def(s).innerType as z.ZodTypeAny;
    } else {
      break;
    }
  }
  return { inner: s, required, defaultValue };
}

function fieldFor(name: string, schema: z.ZodTypeAny): FormField {
  const { inner, required, defaultValue } = unwrap(schema);
  const tn = def(inner).typeName;

  if (JSON_FIELDS.has(name)) return { name, kind: "json", required, defaultValue };

  switch (tn) {
    case "ZodString":
      return {
        name,
        kind: LONG_TEXT.has(name) ? "textarea" : "text",
        required,
        defaultValue,
      };
    case "ZodNumber":
      return { name, kind: "number", required, defaultValue };
    case "ZodEnum":
      return {
        name,
        kind: "select",
        required,
        options: (def(inner).values as string[]) ?? [],
        defaultValue,
      };
    case "ZodArray":
      return { name, kind: "string-array", required, defaultValue };
    case "ZodRecord":
    case "ZodUnknown":
    case "ZodAny":
      return { name, kind: "json", required, defaultValue };
    default:
      return { name, kind: "json", required, defaultValue };
  }
}

/**
 * Returns the form fields for a config schema, or `null` when the schema isn't a
 * plain object (caller falls back to a raw-JSON editor).
 */
export function zodToFormFields(schema: z.ZodTypeAny): FormField[] | null {
  // .strict() keeps the type as ZodObject; unwrap any effects defensively.
  const obj = schema as unknown as { shape?: Record<string, z.ZodTypeAny>; _def: ZodDef };
  if (def(schema).typeName !== "ZodObject" || !obj.shape) return null;
  return Object.entries(obj.shape)
    .filter(([name]) => !SKIP.has(name))
    .map(([name, field]) => fieldFor(name, field));
}

/** Seed a new node's config from the schema's field defaults. */
export function defaultConfig(schema: z.ZodTypeAny): Record<string, unknown> {
  const fields = zodToFormFields(schema);
  if (!fields) return {};
  const cfg: Record<string, unknown> = {};
  for (const f of fields) {
    if (f.defaultValue !== undefined) cfg[f.name] = f.defaultValue;
  }
  return cfg;
}
