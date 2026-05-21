// Package backoff computes per-attempt retry delays for the worker's
// failPersistAndJoin retry branch. Sprint 5 retried immediately
// (ADR-016); Sprint 6 swaps Producer.Enqueue for Producer.EnqueueAfter
// inside the same branch, with the delay computed here.
//
// Curve: min(maxDelay, base * 2^(attempt-1)) * jitter,
//
//	jitter ~ Uniform[jitterMin, jitterMax).
//
// Defaults (overridable via env / per-node config):
//
//	base       = 1s
//	maxDelay   = 60s
//	jitterMin  = 0.5
//	jitterMax  = 1.5
//
// The jitter window is symmetric around 1.0 so the *expected* delay
// matches the unjittered curve while the variance smooths thundering-
// herd retry storms (full jitter, ADR-018 records the rationale).
//
// `attempt` is the attempt number that JUST FAILED. The delay returned
// is how long to wait before delivering the NEXT attempt
// (attempt+1). attempt < 1 is treated as 1; attempt >= 30 is clamped at
// maxDelay (2^30 already overflows int64 nanoseconds for any plausible
// base).
package backoff

import (
	"math/rand/v2"
	"time"
)

// Config controls the curve shape. Zero-valued fields fall back to the
// package defaults at Delay() time so callers can pass partial configs
// merged from env / per-node config.
type Config struct {
	Base      time.Duration
	MaxDelay  time.Duration
	JitterMin float64
	JitterMax float64

	// rng is an injection point for deterministic tests. Production
	// code leaves it nil and Delay falls back to math/rand/v2's
	// concurrency-safe global source.
	rng func() float64
}

// Package defaults; exported for callers that want to inspect or
// extend.
const (
	DefaultBase      = 1 * time.Second
	DefaultMaxDelay  = 60 * time.Second
	DefaultJitterMin = 0.5
	DefaultJitterMax = 1.5

	// maxAttemptShift caps the 2^(attempt-1) growth. 2^30 seconds is
	// already 34 years; anything beyond this is just MaxDelay clamped.
	maxAttemptShift = 30
)

// Delay returns how long to wait before redelivering attempt+1.
//
//	attempt < 1  →  treated as attempt = 1 (returns ~Base)
//	attempt huge →  returns MaxDelay
//	cfg.* == 0   →  package defaults are used
func Delay(attempt int, cfg Config) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	base := cfg.Base
	if base <= 0 {
		base = DefaultBase
	}
	maxDelay := cfg.MaxDelay
	if maxDelay <= 0 {
		maxDelay = DefaultMaxDelay
	}
	jMin := cfg.JitterMin
	if jMin <= 0 {
		jMin = DefaultJitterMin
	}
	jMax := cfg.JitterMax
	if jMax <= 0 {
		jMax = DefaultJitterMax
	}
	if jMax < jMin {
		// Inverted window (operator typo). Force sane defaults — strict
		// `<` so callers can pass jMin == jMax to disable jitter.
		jMin, jMax = DefaultJitterMin, DefaultJitterMax
	}

	shift := attempt - 1
	if shift > maxAttemptShift {
		shift = maxAttemptShift
	}
	// Compute base * 2^(attempt-1) without risking int64 overflow.
	// time.Duration is int64 nanoseconds; base*2^30 = 1s << 30 ≈ 34
	// years — fine. Larger shifts saturate via the explicit clamp.
	scaled := base << uint(shift) //nolint:gosec // shift bounded by maxAttemptShift
	if scaled < base {            // overflow guard
		scaled = maxDelay
	}
	if scaled > maxDelay {
		scaled = maxDelay
	}

	r := cfg.rng
	if r == nil {
		r = rand.Float64 //nolint:gosec // jitter, not crypto
	}
	jitter := jMin + r()*(jMax-jMin)

	out := time.Duration(float64(scaled) * jitter)
	if out > maxDelay {
		out = maxDelay
	}
	if out < 0 {
		out = 0
	}
	return out
}

// WithRNG returns a copy of cfg whose Delay calls use the supplied
// deterministic float source. Intended for tests; production code
// passes cfg unmodified and Delay falls back to math/rand/v2's global.
func (c Config) WithRNG(rng func() float64) Config {
	c.rng = rng
	return c
}
