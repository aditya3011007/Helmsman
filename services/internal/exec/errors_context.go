package exec

import "context"

// Populate the sentinels declared in errors.go without spreading the
// "context" import across every file that wants the typed-error
// helpers.
func init() {
	errContextCanceled = context.Canceled
	errContextDeadlineExceeded = context.DeadlineExceeded
}
