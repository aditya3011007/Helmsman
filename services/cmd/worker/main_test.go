package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/helmsman/helmsman/internal/queue"
)

// ─── parseFlags ──────────────────────────────────────────────────────────────

func TestParseFlags_Defaults(t *testing.T) {
	t.Setenv(queue.EnvConsumerID, "env-id")
	var stderr bytes.Buffer
	cfg, err := parseFlags(nil, &stderr)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if cfg.ConsumerID != "env-id" {
		t.Errorf("consumer id: got %q, want env-id", cfg.ConsumerID)
	}
	if cfg.Concurrency != 4 {
		t.Errorf("concurrency: got %d, want 4", cfg.Concurrency)
	}
}

func TestParseFlags_ConsumerIDFlagWinsOverEnv(t *testing.T) {
	t.Setenv(queue.EnvConsumerID, "env-id")
	var stderr bytes.Buffer
	cfg, err := parseFlags([]string{"--consumer-id", "flag-id"}, &stderr)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if cfg.ConsumerID != "flag-id" {
		t.Errorf("consumer id: got %q, want flag-id", cfg.ConsumerID)
	}
}

func TestParseFlags_EmptyEnvFallsBackToHostname(t *testing.T) {
	t.Setenv(queue.EnvConsumerID, "")
	var stderr bytes.Buffer
	cfg, err := parseFlags(nil, &stderr)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if cfg.ConsumerID == "" {
		t.Error("consumer id should fall back to hostname, got empty")
	}
}

func TestParseFlags_RejectsZeroConcurrency(t *testing.T) {
	var stderr bytes.Buffer
	_, err := parseFlags([]string{"--concurrency", "0"}, &stderr)
	if err == nil || !strings.Contains(err.Error(), "concurrency") {
		t.Errorf("err: %v", err)
	}
}

func TestParseFlags_VersionFlagShortCircuits(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := parseFlags([]string{"--version"}, &stderr)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !cfg.ShowVersion {
		t.Error("expected ShowVersion=true")
	}
}

func TestParseFlags_HelpFlagShortCircuits(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := parseFlags([]string{"--help"}, &stderr)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !cfg.ShowHelp {
		t.Error("expected ShowHelp=true")
	}
}

// ─── newLogger ───────────────────────────────────────────────────────────────

func TestNewLogger_JSONFormat(t *testing.T) {
	t.Setenv("ENGINE_LOG_FORMAT", "json")
	if newLogger(&bytes.Buffer{}) == nil {
		t.Fatal("nil logger")
	}
}

func TestNewLogger_TextFormat(t *testing.T) {
	t.Setenv("ENGINE_LOG_FORMAT", "text")
	if newLogger(&bytes.Buffer{}) == nil {
		t.Fatal("nil logger")
	}
}

// ─── health endpoint env handling ────────────────────────────────────────────

func TestHealthAddr_DefaultWhenEnvUnset(t *testing.T) {
	t.Setenv(EnvHealthAddr, "")
	if got := healthAddrFromEnvOrDefault(); got != defaultHealthAddr {
		t.Errorf("default addr: got %q, want %q", got, defaultHealthAddr)
	}
}

func TestHealthAddr_EnvOverride(t *testing.T) {
	t.Setenv(EnvHealthAddr, ":9999")
	if got := healthAddrFromEnvOrDefault(); got != ":9999" {
		t.Errorf("override addr: got %q, want :9999", got)
	}
}

// ─── run() with no Postgres available → operational exit code ────────────────
//
// Covers the early-return path in run() without standing up a real
// Postgres. Mirrors the engine CLI's TestRunCmd_NoDatabaseURLExits2.

func TestRun_NoDatabaseURLExitsOperational(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	cfg := Config{ConsumerID: "test", Concurrency: 1}
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	code := run(context.Background(), cfg, logger)
	if code != exitOperational {
		t.Errorf("exit: got %d, want %d", code, exitOperational)
	}
}
