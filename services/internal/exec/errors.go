// Sprint 6 / ADR-017 typed error taxonomy.
//
// Sprint 5 had a single binary distinction (`*PermanentError` =
// "don't retry"; anything else = "retry"). Sprint 6 needs richer
// semantics so the processor can pick the right backoff curve and so
// the UI + traces can group failures by cause. The taxonomy below
// names every concrete failure mode the existing executors can
// produce. New classes can be added without changing the type
// signatures — Class is a plain string carried alongside the wrapped
// cause.
//
// Two top-level kinds:
//
//	*TransientError   → retried under the worker's backoff policy
//	                    until MaxAttempts is reached, then DLQ'd.
//	*PermanentError   → goes straight to DLQ (no retries).
//
// Anything an executor returns that isn't wrapped (a bare `error`)
// is classified as `Transient.Unknown` by the processor — retry on
// the side of caution.
package exec

import (
	"errors"
	"fmt"
	"time"
)

// Stable class strings. Persisted on `node_runs.error_class`
// (S06-03 migration) and surfaced in logs + UI. Stability matters:
// dashboards and alerts grep on these names.
const (
	// ── Transient (eligible for retry) ─────────────────────────────────
	// ClassNetwork covers DNS, connection-refused, TLS handshake,
	// transport reset — anything below the HTTP-status layer.
	ClassNetwork = "network"
	// ClassHTTP5xx covers any 5xx response from action.http.
	ClassHTTP5xx = "http_5xx"
	// ClassTimeout covers ctx.DeadlineExceeded from the per-attempt
	// timeout (NOT a user cancel — that's ClassCancelled).
	ClassTimeout = "timeout"
	// ClassUnknown is the default for errors that reach the
	// processor without a typed wrapper. Retried; metric'd so we
	// can grep for uncategorised tails upstream.
	ClassUnknown = "unknown"
	// ClassAIExhausted (Sprint 8 / ADR-023) covers the ai-service
	// reporting that EVERY free-tier provider (Groq → Gemini →
	// OpenRouter) failed or was rate-limited in sequence (HTTP 502
	// all_providers_exhausted). Transient under the standard
	// MaxAttempts cap: a brief multi-provider 429 spike recovers,
	// a genuine outage fails cleanly after the cap.
	ClassAIExhausted = "ai_exhausted"
	// ClassAIUnavailable (Sprint 8) covers the ai-service itself being
	// unreachable / 5xx / slow (network, timeout, unexpected status).
	// Transient — the service may be mid-restart or briefly overloaded.
	ClassAIUnavailable = "ai_unavailable"

	// ── Permanent (no retry) ───────────────────────────────────────────
	// ClassHTTP4xx covers any 4xx response from action.http.
	ClassHTTP4xx = "http_4xx"
	// ClassConfig covers executor-detected misconfiguration —
	// missing required fields, invalid URLs, panics, etc.
	ClassConfig = "config"
	// ClassTemplate covers `{{nodeId.field}}` resolution failures —
	// upstream output missing, path doesn't exist, etc.
	ClassTemplate = "template"
	// ClassCancelled covers user-initiated cancellation
	// (POST /runs/:id/cancel propagating into execCtx). Sprint 6
	// declares the class; the cancel signal that produces it lands
	// in S06-06.
	ClassCancelled = "cancelled"
)

// TransientError wraps an error the retry policy SHOULD retry.
type TransientError struct {
	Class string
	Cause error
}

// Error returns a `transient[<class>]: <cause>`-shaped message.
func (e *TransientError) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause == nil {
		return fmt.Sprintf("transient[%s]", e.Class)
	}
	return fmt.Sprintf("transient[%s]: %s", e.Class, e.Cause.Error())
}

// Unwrap exposes the underlying cause for errors.Is / errors.As.
func (e *TransientError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// PermanentError wraps an error the retry policy MUST NOT retry.
type PermanentError struct {
	Class string
	Cause error
}

// Error returns a `permanent[<class>]: <cause>`-shaped message.
func (e *PermanentError) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause == nil {
		return fmt.Sprintf("permanent[%s]", e.Class)
	}
	return fmt.Sprintf("permanent[%s]: %s", e.Class, e.Cause.Error())
}

// Unwrap exposes the underlying cause for errors.Is / errors.As.
func (e *PermanentError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ─── Constructors ────────────────────────────────────────────────────────────

// Transient wraps cause in a *TransientError with the supplied class.
// nil cause is still wrapped (so callers can distinguish "nothing"
// from "transient nothing" if needed; in practice they should always
// pass a real error).
func Transient(class string, cause error) error {
	if class == "" {
		class = ClassUnknown
	}
	return &TransientError{Class: class, Cause: cause}
}

// Transientf builds a transient error from a printf-style format.
func Transientf(class, format string, a ...any) error {
	if class == "" {
		class = ClassUnknown
	}
	return &TransientError{Class: class, Cause: fmt.Errorf(format, a...)}
}

// Permanent wraps cause in a *PermanentError with the supplied class.
func Permanent(class string, cause error) error {
	if class == "" {
		class = ClassConfig
	}
	return &PermanentError{Class: class, Cause: cause}
}

// Permanentf builds a permanent error from a printf-style format.
func Permanentf(class, format string, a ...any) error {
	if class == "" {
		class = ClassConfig
	}
	return &PermanentError{Class: class, Cause: fmt.Errorf(format, a...)}
}

// ─── Inspection helpers ──────────────────────────────────────────────────────

// IsPermanent reports whether err (or anything wrapped beneath it) is
// a *PermanentError.
func IsPermanent(err error) bool {
	var p *PermanentError
	return errors.As(err, &p)
}

// IsTransient reports whether err (or anything wrapped beneath it) is
// a *TransientError. A bare (un-wrapped) error is NOT transient by
// this check — callers in the processor treat un-wrapped errors as
// Transient.Unknown by policy, not by type assertion.
func IsTransient(err error) bool {
	var t *TransientError
	return errors.As(err, &t)
}

// ─── Reschedule signal ───────────────────────────────────────────────────────

// Reschedule is the sentinel an executor returns through the error
// slot to say "I'm not done yet — re-deliver me after Delay". It is
// NOT a failure: the worker processor treats it specially, persists
// the node_run row as `delayed` (NOT `failed`), and re-enqueues the
// SAME attempt via Producer.EnqueueAfter.
//
// Used by action.delay (S06-05) to implement waits via the
// delayed-enqueue mechanism rather than blocking a worker goroutine
// inside time.Sleep. New executors can opt into the pattern by
// returning a *Reschedule whenever they want to yield the worker
// without consuming an attempt.
//
// Reschedule does NOT consume an attempt — the same `attempt`
// number is re-delivered.
type Reschedule struct {
	Delay time.Duration
}

// Error reports the duration. Used only by logs / fallbacks; the
// processor's flow recognises *Reschedule by type, not by message.
func (r *Reschedule) Error() string {
	if r == nil {
		return "reschedule"
	}
	return fmt.Sprintf("reschedule after %s", r.Delay)
}

// AsReschedule reports whether err (or anything wrapped beneath it)
// is a *Reschedule signal, and returns the underlying pointer when
// it is. The processor's Process() pivots on this.
func AsReschedule(err error) (*Reschedule, bool) {
	var r *Reschedule
	if errors.As(err, &r) {
		return r, true
	}
	return nil, false
}

// Classify returns the class string for err. Lookup order:
//
//  1. *PermanentError → its Class.
//  2. *TransientError → its Class.
//  3. error wraps context.Canceled       → ClassCancelled.
//  4. error wraps context.DeadlineExceeded → ClassTimeout.
//  5. anything else → ClassUnknown.
//
// Used by the worker's failPersistAndJoin to populate
// node_runs.error_class without re-classifying inside each
// executor.
func Classify(err error) string {
	if err == nil {
		return ""
	}
	var p *PermanentError
	if errors.As(err, &p) {
		if p.Class == "" {
			return ClassConfig
		}
		return p.Class
	}
	var t *TransientError
	if errors.As(err, &t) {
		if t.Class == "" {
			return ClassUnknown
		}
		return t.Class
	}
	// Stdlib context errors arrive un-wrapped from net/http when an
	// executor's request gets cancelled or times out. The processor
	// will translate them to the appropriate Transient/Permanent
	// class before they hit Classify, but if one slips through bare
	// we still want a sensible class.
	if errors.Is(err, contextCanceled()) {
		return ClassCancelled
	}
	if errors.Is(err, contextDeadlineExceeded()) {
		return ClassTimeout
	}
	return ClassUnknown
}

// Indirection so we don't have to import "context" at the package
// top (keeps the import surface stable across S06-06's cancel work).
func contextCanceled() error         { return errContextCanceled }
func contextDeadlineExceeded() error { return errContextDeadlineExceeded }

// Sentinels populated in errors_context.go (separate file so a single
// "context" import doesn't bleed into every file that includes
// errors.go).
var (
	errContextCanceled         error
	errContextDeadlineExceeded error
)
