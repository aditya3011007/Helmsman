// Package ai is the Go side of Sprint 8's AI nodes: an HTTP Client for the
// Python ai-service, plus the four ai.* executors that call it.
//
// # Surface
//
//	Client       — POST /ai/{summarize,classify,extract,generate,embed}
//	NewClient    — construct with a base URL + per-request timeout
//	RegisterExecutors — register ai.summarize / ai.generate / ai.classify /
//	                    ai.extract into an *exec.Registry (called by the worker)
//
// # Error mapping (ADR-023)
//
// Client.call normalises the ai-service's HTTP response onto the exec error
// taxonomy (ADR-017) so the worker's existing retry/DLQ machinery handles AI
// failures with no special-casing:
//
//	HTTP 200            → *Response, nil
//	HTTP 400 / other 4xx→ Permanent(ClassConfig)        — author must fix the node
//	HTTP 502            → Transient(ClassAIExhausted)    — capped retry (ADR-023)
//	HTTP 503            → Permanent(ClassConfig)         — operator must set keys
//	HTTP 5xx / network  → Transient(ClassAIUnavailable)  — service may be restarting
//	context cancelled   → returned unchanged             — worker cancel path (ADR-020)
//
// A 502 "all_providers_exhausted" thus becomes a transient node failure that
// retries up to JOB_MAX_ATTEMPTS and then fails the run cleanly with
// node_runs.error_class = "ai_exhausted" — it never crashes the run.
//
// # Dependency direction
//
// This package imports internal/exec (for Executor + the error taxonomy) and is
// never imported by it. The executors live here and self-register via
// RegisterExecutors, so the exec core carries no AI dependency — the plugin seam
// of ADR-010. The engine CLI, which never calls RegisterExecutors, fails an ai.*
// node with the registry's standard "no executor registered" permanent error.
package ai
