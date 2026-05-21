package backoff_test

import (
	"math"
	"testing"
	"time"

	"github.com/helmsman/helmsman/internal/backoff"
)

// fixedRNG returns a closure that pops the next value from a slice,
// looping when exhausted. Used to drive Delay deterministically.
func fixedRNG(values ...float64) func() float64 {
	i := 0
	return func() float64 {
		v := values[i%len(values)]
		i++
		return v
	}
}

func TestDelay_DefaultCurveNoJitter(t *testing.T) {
	// Pin the RNG to 0.0 → jitter factor = JitterMin = 0.5.
	cfg := backoff.Config{}.WithRNG(fixedRNG(0.0))

	// Curve semantic: base is clamped to MaxDelay BEFORE jitter is
	// applied, so a low-jitter sample produces a delay <= MaxDelay/2.
	// MaxDelay is the wall-clock ceiling on the JITTERED output —
	// high-jitter samples that exceed MaxDelay get clamped down too.
	cases := []struct {
		attempt   int
		wantMin   time.Duration
		wantMax   time.Duration
		wantClamp bool
	}{
		// base=1s, jitter=0.5 → delay = 1s * 1 * 0.5 = 500ms
		{attempt: 1, wantMin: 500 * time.Millisecond, wantMax: 500 * time.Millisecond},
		// base=1s, attempt 2 → 2s * 0.5 = 1s
		{attempt: 2, wantMin: 1 * time.Second, wantMax: 1 * time.Second},
		// base=1s, attempt 5 → 16s * 0.5 = 8s
		{attempt: 5, wantMin: 8 * time.Second, wantMax: 8 * time.Second},
		// MaxDelay 60s; attempt 12 → 2048s, clamped to 60s base, then
		// * jitter(0.5) = 30s. Confirms MaxDelay is the ceiling on the
		// unjittered curve; low-jitter samples may halve it.
		{attempt: 12, wantMin: 30 * time.Second, wantMax: 30 * time.Second, wantClamp: true},
		// Huge attempt; same clamp behavior.
		{attempt: 9999, wantMin: 30 * time.Second, wantMax: 30 * time.Second, wantClamp: true},
		// attempt < 1 treated as 1.
		{attempt: 0, wantMin: 500 * time.Millisecond, wantMax: 500 * time.Millisecond},
		{attempt: -3, wantMin: 500 * time.Millisecond, wantMax: 500 * time.Millisecond},
	}
	for _, tc := range cases {
		got := backoff.Delay(tc.attempt, cfg)
		if got < tc.wantMin || got > tc.wantMax {
			t.Errorf("Delay(attempt=%d) = %s, want in [%s, %s] (clamp=%v)",
				tc.attempt, got, tc.wantMin, tc.wantMax, tc.wantClamp)
		}
	}
}

func TestDelay_JitterWindowIsRespected(t *testing.T) {
	// Drive the RNG with min/max endpoints to verify the jitter
	// window is honoured at both edges.
	cfg := backoff.Config{
		Base:      1 * time.Second,
		MaxDelay:  60 * time.Second,
		JitterMin: 0.5,
		JitterMax: 1.5,
	}
	low := cfg.WithRNG(fixedRNG(0.0))   // jitter = 0.5
	high := cfg.WithRNG(fixedRNG(1.0))  // jitter ~ 1.5 (open interval — see note)
	mid := cfg.WithRNG(fixedRNG(0.5))   // jitter = 1.0

	// attempt=3 unjittered = 4s. Bands:
	//   low  = 4s * 0.5 = 2s
	//   high = 4s * 1.5 ≈ 6s (upper edge is exclusive, but math.Float
	//          arithmetic at exactly 1.0 hits the upper edge exactly).
	//   mid  = 4s * 1.0 = 4s
	gotLow := backoff.Delay(3, low)
	if got, want := gotLow, 2*time.Second; got != want {
		t.Errorf("low-jitter Delay(3) = %s, want %s", got, want)
	}
	gotMid := backoff.Delay(3, mid)
	if got, want := gotMid, 4*time.Second; got != want {
		t.Errorf("mid-jitter Delay(3) = %s, want %s", got, want)
	}
	gotHigh := backoff.Delay(3, high)
	wantHigh := 6 * time.Second
	// The high edge is the open boundary in the spec (Uniform[a,b))
	// but the test RNG produces exactly 1.0 — accept ±1ms tolerance.
	if got, slack := gotHigh, time.Millisecond; got < wantHigh-slack || got > wantHigh+slack {
		t.Errorf("high-jitter Delay(3) = %s, want ~%s (±%s)", got, wantHigh, slack)
	}
}

func TestDelay_ZeroAndNegativeConfigFallsBackToDefaults(t *testing.T) {
	// Zero config → all defaults apply. Negative inputs treated as zero.
	cases := []struct {
		name string
		cfg  backoff.Config
	}{
		{name: "all-zero", cfg: backoff.Config{}},
		{name: "negatives", cfg: backoff.Config{
			Base:      -1 * time.Second,
			MaxDelay:  -1 * time.Second,
			JitterMin: -1,
			JitterMax: -1,
		}},
		{name: "min>=max-broken", cfg: backoff.Config{
			Base:      1 * time.Second,
			MaxDelay:  60 * time.Second,
			JitterMin: 2.0, JitterMax: 0.5,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := backoff.Delay(1, tc.cfg.WithRNG(fixedRNG(0.5)))
			// With defaults (base=1s, jitter mid=1.0), attempt=1 → ~1s.
			if math.Abs(out.Seconds()-1.0) > 0.05 {
				t.Errorf("fallback delay for %s = %s, want ~1s", tc.name, out)
			}
		})
	}
}

func TestDelay_CustomBaseAndMaxDelay(t *testing.T) {
	cfg := backoff.Config{
		Base:      250 * time.Millisecond,
		MaxDelay:  5 * time.Second,
		JitterMin: 1.0, JitterMax: 1.0, // disable jitter for clean math
	}.WithRNG(fixedRNG(0.5))

	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{1, 250 * time.Millisecond},
		{2, 500 * time.Millisecond},
		{3, 1000 * time.Millisecond},
		{4, 2 * time.Second},
		{5, 4 * time.Second},
		{6, 5 * time.Second}, // 8s clamped to maxDelay=5s
		{7, 5 * time.Second}, // clamp
	}
	for _, tc := range cases {
		got := backoff.Delay(tc.attempt, cfg)
		if got != tc.want {
			t.Errorf("Delay(attempt=%d) = %s, want %s", tc.attempt, got, tc.want)
		}
	}
}

func TestDelay_HugeAttemptDoesNotOverflow(t *testing.T) {
	// Sanity: even with a 1-day base, attempt=999 must not panic / wrap.
	cfg := backoff.Config{
		Base:      24 * time.Hour,
		MaxDelay:  168 * time.Hour, // 1 week
		JitterMin: 1.0, JitterMax: 1.0,
	}.WithRNG(fixedRNG(0.5))
	out := backoff.Delay(999, cfg)
	if out != cfg.MaxDelay {
		t.Errorf("huge attempt with 1d base = %s, want MaxDelay (%s)", out, cfg.MaxDelay)
	}
}
