// Emit `dist/dag-schema.json` from the built zod schemas.
// Runs after `tsc` (see package.json `build` script). The artifact is the
// canonical JSON Schema for the DAG that Go (Sprint 4) and Python (Sprint 8)
// consume — see ADR-007.

import { writeFileSync } from 'node:fs';
import { resolve, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { zodToJsonSchema } from 'zod-to-json-schema';
import { dagSchema, NODE_TYPES } from '../dist/index.js';

const __dirname = dirname(fileURLToPath(import.meta.url));
const OUT = resolve(__dirname, '..', 'dist', 'dag-schema.json');

// $refStrategy: 'none' inlines internal references so the emitted schema
// is self-contained and free of dangling JSON-pointer refs. Without it,
// zod-to-json-schema generates `$ref: "#/definitions/..."` paths that
// only resolve when the caller preserves a `definitions` wrapper — see
// BUG-001 (resolved by S04-02): the previous emit script spread
// `.definitions.Dag` into the root, leaving the refs pointing nowhere.
const emitted = zodToJsonSchema(dagSchema, {
  target: 'jsonSchema7',
  $refStrategy: 'none',
});

const schema = {
  $schema: 'http://json-schema.org/draft-07/schema#',
  $id: 'https://helmsman.dev/schemas/dag.json',
  title: 'Helmsman DAG',
  description:
    'Canonical JSON Schema for a Helmsman workflow DAG. Generated from packages/shared-types/src/dag.ts via zod-to-json-schema. Per-node config schemas are not encoded here — consumers (Go engine, Python ai-service) re-validate config against their own per-type catalogs derived from the registry.',
  ...emitted,
  'x-node-types': NODE_TYPES.map((n) => ({
    type: n.type,
    category: n.category,
    label: n.label,
  })),
};

writeFileSync(OUT, JSON.stringify(schema, null, 2) + '\n');
console.log(`✓ wrote ${OUT}`);
