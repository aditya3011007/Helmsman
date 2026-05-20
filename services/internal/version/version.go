// Package version exposes build-time identification for the engine binary.
//
// The three variables below are injected at link time via -ldflags by the
// engine Makefile and Dockerfile. Defaults make a `go run` invocation print
// something readable even when ldflags weren't applied.
package version

var (
	// Version is the semver-ish release marker. "dev" for unreleased builds.
	Version = "dev"
	// Commit is the short git SHA the binary was built from.
	Commit = "unknown"
	// BuildDate is an ISO-8601 timestamp set at link time.
	BuildDate = "unknown"
)
