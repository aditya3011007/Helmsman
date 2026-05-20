package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunNoArgsShowsUsageAndExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(nil, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
	if !strings.Contains(stderr.String(), "Subcommands:") {
		t.Fatalf("expected usage on stderr, got: %q", stderr.String())
	}
}

func TestRunVersionPrintsBannerAndExits0(t *testing.T) {
	for _, flag := range []string{"version", "-v", "--version"} {
		t.Run(flag, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run([]string{flag}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("%s: expected exit 0, got %d (stderr=%q)", flag, code, stderr.String())
			}
			if !strings.HasPrefix(stdout.String(), "engine ") {
				t.Fatalf("%s: expected version banner on stdout, got %q", flag, stdout.String())
			}
		})
	}
}

func TestRunHelpPrintsUsageAndExits0(t *testing.T) {
	for _, flag := range []string{"help", "-h", "--help"} {
		t.Run(flag, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run([]string{flag}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("%s: expected exit 0, got %d", flag, code)
			}
			if !strings.Contains(stdout.String(), "Subcommands:") {
				t.Fatalf("%s: expected usage on stdout, got %q", flag, stdout.String())
			}
		})
	}
}

func TestRunUnknownSubcommandExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"bogus"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
	if !strings.Contains(stderr.String(), "unknown subcommand") {
		t.Fatalf("expected error message on stderr, got %q", stderr.String())
	}
}
