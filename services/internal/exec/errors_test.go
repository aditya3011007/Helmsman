package exec_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/helmsman/helmsman/internal/exec"
)

// ─── Constructors + IsTransient / IsPermanent ────────────────────────────────

func TestTransient_ConstructorAndClassifier(t *testing.T) {
	cause := errors.New("upstream 503")
	err := exec.Transient(exec.ClassHTTP5xx, cause)

	if !exec.IsTransient(err) {
		t.Error("IsTransient should return true for *TransientError")
	}
	if exec.IsPermanent(err) {
		t.Error("IsPermanent should return false for *TransientError")
	}
	if !errors.Is(err, cause) {
		t.Error("errors.Is should walk through TransientError.Cause")
	}
	if got := exec.Classify(err); got != exec.ClassHTTP5xx {
		t.Errorf("Classify: got %q, want %q", got, exec.ClassHTTP5xx)
	}
}

func TestTransientf_FormatAndClass(t *testing.T) {
	err := exec.Transientf(exec.ClassNetwork, "dial %s: refused", "10.0.0.1:443")
	if !exec.IsTransient(err) {
		t.Fatal("expected transient")
	}
	const want = "transient[network]: dial 10.0.0.1:443: refused"
	if got := err.Error(); got != want {
		t.Errorf("Error(): got %q, want %q", got, want)
	}
}

func TestPermanent_ConstructorAndClassifier(t *testing.T) {
	cause := errors.New("missing 'url'")
	err := exec.Permanent(exec.ClassConfig, cause)

	if !exec.IsPermanent(err) {
		t.Error("IsPermanent should return true for *PermanentError")
	}
	if exec.IsTransient(err) {
		t.Error("IsTransient should return false for *PermanentError")
	}
	if got := exec.Classify(err); got != exec.ClassConfig {
		t.Errorf("Classify: got %q, want %q", got, exec.ClassConfig)
	}
}

func TestTransient_EmptyClassDefaultsToUnknown(t *testing.T) {
	err := exec.Transient("", errors.New("boom"))
	if got := exec.Classify(err); got != exec.ClassUnknown {
		t.Errorf("empty-class Transient classified as %q, want %q", got, exec.ClassUnknown)
	}
}

func TestPermanent_EmptyClassDefaultsToConfig(t *testing.T) {
	err := exec.Permanent("", errors.New("boom"))
	if got := exec.Classify(err); got != exec.ClassConfig {
		t.Errorf("empty-class Permanent classified as %q, want %q", got, exec.ClassConfig)
	}
}

// ─── Classify ────────────────────────────────────────────────────────────────

func TestClassify_NilReturnsEmpty(t *testing.T) {
	if got := exec.Classify(nil); got != "" {
		t.Errorf("Classify(nil) = %q, want empty", got)
	}
}

func TestClassify_BareErrorIsUnknown(t *testing.T) {
	if got := exec.Classify(errors.New("never wrapped")); got != exec.ClassUnknown {
		t.Errorf("bare error classified as %q, want %q", got, exec.ClassUnknown)
	}
}

func TestClassify_RecognizesContextCanceled(t *testing.T) {
	if got := exec.Classify(context.Canceled); got != exec.ClassCancelled {
		t.Errorf("context.Canceled classified as %q, want %q", got, exec.ClassCancelled)
	}
	// Also walks through wrapping.
	wrapped := fmt.Errorf("dial: %w", context.Canceled)
	if got := exec.Classify(wrapped); got != exec.ClassCancelled {
		t.Errorf("wrapped context.Canceled classified as %q, want %q", got, exec.ClassCancelled)
	}
}

func TestClassify_RecognizesContextDeadlineExceeded(t *testing.T) {
	if got := exec.Classify(context.DeadlineExceeded); got != exec.ClassTimeout {
		t.Errorf("context.DeadlineExceeded classified as %q, want %q", got, exec.ClassTimeout)
	}
	wrapped := fmt.Errorf("client.Do: %w", context.DeadlineExceeded)
	if got := exec.Classify(wrapped); got != exec.ClassTimeout {
		t.Errorf("wrapped context.DeadlineExceeded classified as %q, want %q", got, exec.ClassTimeout)
	}
}

func TestClassify_NestedTypedWrappers(t *testing.T) {
	// Permanent wrapping a Transient — outer wrapper wins.
	inner := exec.Transient(exec.ClassNetwork, errors.New("dns refused"))
	outer := exec.Permanent(exec.ClassConfig, inner)
	if got := exec.Classify(outer); got != exec.ClassConfig {
		t.Errorf("nested classify = %q, want outer %q", got, exec.ClassConfig)
	}
	// IsPermanent walks through everything.
	if !exec.IsPermanent(outer) {
		t.Error("outer permanent should match IsPermanent")
	}
}

// ─── Stable class string contract ────────────────────────────────────────────

// Stability matters: dashboards + alerts grep on these strings. Snapshot the
// known values so a future careless rename surfaces here loudly.
func TestClassStrings_AreStable(t *testing.T) {
	want := map[string]string{
		"ClassNetwork":       "network",
		"ClassHTTP5xx":       "http_5xx",
		"ClassTimeout":       "timeout",
		"ClassUnknown":       "unknown",
		"ClassAIExhausted":   "ai_exhausted",
		"ClassAIUnavailable": "ai_unavailable",
		"ClassHTTP4xx":       "http_4xx",
		"ClassConfig":        "config",
		"ClassTemplate":      "template",
		"ClassCancelled":     "cancelled",
	}
	got := map[string]string{
		"ClassNetwork":       exec.ClassNetwork,
		"ClassHTTP5xx":       exec.ClassHTTP5xx,
		"ClassTimeout":       exec.ClassTimeout,
		"ClassUnknown":       exec.ClassUnknown,
		"ClassAIExhausted":   exec.ClassAIExhausted,
		"ClassAIUnavailable": exec.ClassAIUnavailable,
		"ClassHTTP4xx":       exec.ClassHTTP4xx,
		"ClassConfig":        exec.ClassConfig,
		"ClassTemplate":      exec.ClassTemplate,
		"ClassCancelled":     exec.ClassCancelled,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q (renaming a class string would invalidate dashboards/alerts; deprecate-then-replace instead)", k, got[k], v)
		}
	}
}
