package exec

import (
	"errors"
	"fmt"
)

// PermanentError wraps an error that the runner / Sprint-6 retry policy
// MUST NOT retry. Use it when the failure is in the workflow definition
// (bad config, template resolution failure, schema-rejected payload, a
// 4xx HTTP response that won't change on the next attempt). Anything
// not wrapped in PermanentError is treated as transient and becomes
// eligible for the retry/backoff policy added in Sprint 6.
type PermanentError struct {
	Cause error
}

func (e *PermanentError) Error() string {
	if e.Cause == nil {
		return "permanent error"
	}
	return "permanent error: " + e.Cause.Error()
}

func (e *PermanentError) Unwrap() error { return e.Cause }

// Permanent wraps cause in a *PermanentError. nil in → nil out.
func Permanent(cause error) error {
	if cause == nil {
		return nil
	}
	return &PermanentError{Cause: cause}
}

// Permanentf builds a permanent error from a printf-style format.
func Permanentf(format string, a ...any) error {
	return &PermanentError{Cause: fmt.Errorf(format, a...)}
}

// IsPermanent reports whether err (or anything wrapped beneath it) is a
// *PermanentError. Sprint 6's retry classifier will key on this.
func IsPermanent(err error) bool {
	var p *PermanentError
	return errors.As(err, &p)
}
