# @helmsman/shared-types

Canonical source of truth for the Helmsman DAG schema. Used by:

- **`@helmsman/gateway`** (Sprint 2+) — imports zod schemas for request-body validation, the registry for node-type lookup, and the validator for DAG integrity checks.
- **Future Go engine + worker** (Sprint 4+) — consume the generated `dist/dag-schema.json` (JSON Schema Draft 7) for parser-side validation.
- **Future Python ai-service** (Sprint 8+) — same JSON Schema artifact via pydantic.
- **Future frontend** (Sprint 9+) — imports the registry to render the node side panel and to client-side-validate the DAG before save.

> Authoring rule: zod schemas in `src/` are the only source of truth. The JSON Schema file is **derived** at build time via `zod-to-json-schema`. Never edit `dist/dag-schema.json` by hand. See [ADR-007](../../.helm/DECISIONS.md#adr-007-dag-schema-source-of-truth--zod-with-json-schema-derived).

## Exports

```ts
import {
  // schemas + types
  dagSchema, nodeSchema, edgeSchema, positionSchema, nodeIdSchema,
  type Dag, type Node, type Edge, type Position,

  // registry
  NODE_TYPES, getNodeDescriptor, listNodeTypes,
  type NodeTypeDescriptor, type NodeCategory,

  // graph algorithms
  detectCycle, topoLevels,
  type CycleResult,

  // templates
  parseTemplates, collectTemplates,
  type ParsedTemplate,

  // validator (composes all of the above)
  validateDag,
  type ValidateResult, type ValidationError, type ValidationErrorCode,
} from '@helmsman/shared-types';
```

The JSON Schema artifact is at `@helmsman/shared-types/dag-schema.json` after build:

```ts
import dagJsonSchema from '@helmsman/shared-types/dag-schema.json' assert { type: 'json' };
```

## Build

```bash
# From repo root (recommended — uses workspaces)
npm install
npm run build:shared-types

# Or from this directory
npm run build      # tsc + emit-json-schema.mjs
```

Build output: `dist/index.js` + `dist/index.d.ts` + `dist/dag-schema.json`.

## Adding a new node type

1. Define a zod config schema in `src/registry.ts` (use `.strict()` so unknown fields are rejected).
2. Append an entry to `NODE_TYPES` with `{ type, category, label, configSchema }`.
3. Add a test in `tests/registry.test.ts` covering at least one valid and one invalid config.
4. Run `npm run build` — the new type appears in the registry's `x-node-types` extension in `dist/dag-schema.json`.
5. The engine (Sprint 4+) and frontend (Sprint 9+) pick up the new type by re-importing the package.

That's it. The validator (`validateDag()`) and the gateway routes consume the registry indirectly — no other code needs to change.

## DAG validation pipeline

`validateDag(input)` runs the following checks in order; the first batch of failures is returned:

1. **Shape** — zod parse against `dagSchema`. Catches missing fields, wrong types, malformed node IDs.
2. **Duplicate node IDs** — every `node.id` must be unique.
3. **Per-node config** — each node's `config` is validated against the registry's per-type schema.
4. **Edges** — no self-loops; both `source` and `target` must exist in `nodes`.
5. **Cycles** — DFS detection; cycle path is returned in `nodes`.
6. **Templates** — every `{{nodeId.field}}` token in any string in any node's config:
   - must be structurally well-formed
   - must reference a `nodeId` that exists in the DAG
   - must reference an `nodeId` that is a transitive **ancestor** of the containing node (so the template is resolvable at execution time)

Each error carries `{ code, message, path?, nodes? }` for client-side highlighting.

## Test

```bash
npm test               # vitest run
npm run test:watch     # interactive
```

42+ tests across `cycle`, `templating`, `registry`, `validate`. Coverage thresholds 80%/70% enforced.
