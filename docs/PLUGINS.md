# Helmsman node plugins

> How to add a workflow node type. The whole point of Helmsman's architecture is
> that this is a **two-file change** — you never touch the engine core, the
> dispatcher, the gateway routes, or the frontend components. See **ADR-010**
> (executor seam) and **ADR-029** (this contract).

## The contract, in one picture

```
                         ┌──────────────────────────────────────────────┐
  packages/shared-types  │  NODE_TYPES registry (the SINGLE source of    │
  (TS, the contract's    │  truth for a node type's identity + config):  │
   declarative half)     │    { type, category, label, configSchema:zod }│
                         └───────────────┬──────────────────────────────┘
        drives, with no per-type code:   │
          • the editor palette (grouped by category)                     │
          • the per-node config side-panel (zod → form fields)           │
          • client-side + gateway DAG validation                          │
          • the exported JSON Schema the Go engine validator compiles     │
                                          │
                         ┌────────────────▼──────────────────────────────┐
  services/internal/exec │  exec.Executor (the contract's behavioral half)│
  (Go, the runtime half) │    Execute(ctx, NodeView, Inputs) (Output, err)│
                         │  registered via Registry.Register(type, exec)  │
                         └────────────────────────────────────────────────┘
```

A node type is **in-contract** iff it is defined entirely by those two surfaces.
It is **off-limits** to edit `internal/dag`, `internal/runner`, `internal/worker`
(processor), the gateway route handlers, or any frontend component to add one.

## Add a node type in 5 steps

1. **Declare it in shared-types** (`packages/shared-types/src/registry.ts`):
   - Write a strict zod `configSchema` for the node's config.
   - Add a `NodeTypeDescriptor` `{ type, category, label, configSchema }` to `NODE_TYPES`.
   - `category` is one of `trigger | action | logic | ai` (drives palette grouping + colour/icon).
2. **Rebuild the JSON Schema artifact** the Go validator uses: `npm run build:shared-types`
   (emits `packages/shared-types/dist/dag-schema.json`, ref-free — see BUG-001).
3. **Implement the executor** (`services/internal/exec/<yourtype>.go`):
   - A type implementing `Executor` (`Execute(ctx, node NodeView, inputs Inputs) (Output, error)`).
   - Read config from `node.Config` (already schema-validated upstream). Resolve any
     `{{nodeId.field}}` templates with the shared template engine (ADR-011) — see
     `actiontransform.go` / `actiontemplate.go` for the pattern.
   - Return an `Output` (a `map[string]any`, JSON-serializable) on success.
4. **Register it**: add one line to `RegisterBuiltins` in `services/internal/exec/builtins.go`
   (or, for executors with external dependencies like the AI client, a sibling
   `RegisterX(reg, deps)` wired in the worker + engine `serve` mains — mirror
   `ai.RegisterExecutors`).
5. **Test it**: a Go unit test for the executor (success + a `permanent[...]`/`transient[...]`
   error path) and a shared-types test for the schema. The `internal/dag` registry
   consistency test asserts the Go registry and the shared-types registry agree —
   so a node declared on one side but missing on the other fails CI.

That's it. The palette, config panel, validators, live canvas, and run drawer all
pick the node up from the registry automatically.

## The runtime view your executor receives

`NodeView` (see `executor.go`): `{ ID, Type, Config, Attempt, StartedAt, TriggerPayload }`.
`Inputs` maps **direct-parent** node ids → that parent's `Output`. Executors are pure
(input → output); they do not traverse the graph.

## Error semantics (ADR-017)

- Return a **`*exec.PermanentError`** (`exec.Permanent(class, err)` / `exec.Permanentf`)
  for failures that won't succeed on retry (bad config, template miss, 4xx) — the run
  fails fast and downstream nodes are skipped.
- Return a **`*exec.TransientError`** (or a plain error, treated as transient) for
  retryable failures (network, 5xx, timeout) — the worker retries with backoff up to
  `JOB_MAX_ATTEMPTS`, then dead-letters.
- Honour `ctx` cancellation (run-cancel propagation, ADR-020).

## Worked example

`action.template` (Sprint 11 / S11-02) is the reference plugin: a `{ template: string }`
config + `actiontemplate.go` that renders the template against `inputs` and outputs
`{ rendered }`. It was added touching **only** `registry.ts` + the executor + its
registration line — the proof that the contract holds.
