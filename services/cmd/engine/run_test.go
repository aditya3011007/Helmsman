package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/store"
)

// ─── loadPayload ─────────────────────────────────────────────────────────────

func TestLoadPayload_EmptyReturnsNil(t *testing.T) {
	got, err := loadPayload("")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != nil {
		t.Errorf("got %v, want nil", got)
	}
}

func TestLoadPayload_InlineJSON(t *testing.T) {
	got, err := loadPayload(`{"hello":"world","n":3}`)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	m, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("type: got %T", got)
	}
	if m["hello"] != "world" || m["n"] != float64(3) {
		t.Errorf("got %v", m)
	}
}

func TestLoadPayload_FromFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "payload.json")
	if err := os.WriteFile(p, []byte(`[1,2,3]`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadPayload("@" + p)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	arr, ok := got.([]any)
	if !ok || !reflect.DeepEqual(arr, []any{float64(1), float64(2), float64(3)}) {
		t.Errorf("got %#v", got)
	}
}

func TestLoadPayload_FileMissing(t *testing.T) {
	_, err := loadPayload("@/no/such/file.json")
	if err == nil || !strings.Contains(err.Error(), "read file") {
		t.Errorf("err: %v", err)
	}
}

func TestLoadPayload_BadJSON(t *testing.T) {
	_, err := loadPayload(`{not json`)
	if err == nil || !strings.Contains(err.Error(), "parse json") {
		t.Errorf("err: %v", err)
	}
}

// ─── printNodeLine ───────────────────────────────────────────────────────────

// ─── printPolledNodeLine (Sprint 5 replacement for printNodeLine) ───────────

func TestPrintPolledNodeLine_Success(t *testing.T) {
	started := time.Now()
	finished := started.Add(7 * time.Millisecond)
	var buf bytes.Buffer
	printPolledNodeLine(&buf, &store.NodeRun{
		NodeID: "n1", NodeType: "trigger.manual", Status: store.NodeSuccess,
		StartedAt: &started, FinishedAt: &finished,
	})
	out := buf.String()
	if !strings.Contains(out, "✓ n1 trigger.manual success") || !strings.Contains(out, "7ms") {
		t.Errorf("unexpected line: %q", out)
	}
}

func TestPrintPolledNodeLine_Failure(t *testing.T) {
	started := time.Now()
	finished := started.Add(250 * time.Millisecond)
	var buf bytes.Buffer
	printPolledNodeLine(&buf, &store.NodeRun{
		NodeID: "n2", NodeType: "action.http", Status: store.NodeFailed,
		StartedAt: &started, FinishedAt: &finished, Error: "boom",
	})
	out := buf.String()
	if !strings.Contains(out, "✗ n2 action.http failed") {
		t.Errorf("expected ✗ failed line, got %q", out)
	}
	if !strings.Contains(out, "boom") {
		t.Errorf("expected error message, got %q", out)
	}
}

func TestPrintPolledNodeLine_Skipped(t *testing.T) {
	var buf bytes.Buffer
	printPolledNodeLine(&buf, &store.NodeRun{
		NodeID: "n3", NodeType: "action.transform", Status: store.NodeSkipped,
	})
	if !strings.Contains(buf.String(), "⊘ n3 action.transform skipped") {
		t.Errorf("unexpected line: %q", buf.String())
	}
}

// ─── isTerminalNodeStatus / pollIntervalFromEnv / pollTimeoutFromEnv ───────

func TestIsTerminalNodeStatus(t *testing.T) {
	for _, s := range []string{store.NodeSuccess, store.NodeFailed, store.NodeSkipped} {
		if !isTerminalNodeStatus(s) {
			t.Errorf("expected %s terminal", s)
		}
	}
	for _, s := range []string{store.NodePending, store.NodeRunning, ""} {
		if isTerminalNodeStatus(s) {
			t.Errorf("expected %s non-terminal", s)
		}
	}
}

func TestPollIntervalFromEnv_Default(t *testing.T) {
	t.Setenv("ENGINE_RUN_POLL_MS", "")
	if pollIntervalFromEnv() != 250*time.Millisecond {
		t.Errorf("default poll interval wrong")
	}
}

func TestPollIntervalFromEnv_Override(t *testing.T) {
	t.Setenv("ENGINE_RUN_POLL_MS", "750")
	if pollIntervalFromEnv() != 750*time.Millisecond {
		t.Errorf("override poll interval wrong")
	}
}

func TestPollIntervalFromEnv_BadValueFallsBack(t *testing.T) {
	t.Setenv("ENGINE_RUN_POLL_MS", "not-a-number")
	if pollIntervalFromEnv() != 250*time.Millisecond {
		t.Errorf("bad value should fall back to default")
	}
}

// ─── runCmd flag-validation paths ────────────────────────────────────────────
//
// These cover the early-return paths in runCmd that don't touch Postgres.
// The full Postgres path is exercised by the e2e tests in services/engine/tests.

func TestRunCmd_NoArgsPrintsUsageAndExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runCmd(nil, &stdout, &stderr)
	if code != exitInvalidConfig {
		t.Errorf("exit: got %d, want %d", code, exitInvalidConfig)
	}
	if !strings.Contains(stderr.String(), "usage: engine run") {
		t.Errorf("expected usage on stderr, got %q", stderr.String())
	}
}

func TestRunCmd_InvalidWorkflowIDExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runCmd([]string{"not-a-uuid"}, &stdout, &stderr)
	if code != exitInvalidConfig {
		t.Errorf("exit: got %d", code)
	}
	if !strings.Contains(stderr.String(), "invalid workflow id") {
		t.Errorf("err msg: got %q", stderr.String())
	}
}

func TestRunCmd_BadInputFlagExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	id := uuid.New().String()
	code := runCmd([]string{"--input", "{not json", id}, &stdout, &stderr)
	if code != exitInvalidConfig {
		t.Errorf("exit: got %d", code)
	}
	if !strings.Contains(stderr.String(), "--input") {
		t.Errorf("err msg: got %q", stderr.String())
	}
}

func TestRunCmd_NoDatabaseURLExits2(t *testing.T) {
	// Clear DATABASE_URL so OpenFromEnv returns the "empty DSN" operational
	// error. This drives the exitOperational path of runCmd in isolation
	// from any Postgres dependency.
	t.Setenv("DATABASE_URL", "")
	var stdout, stderr bytes.Buffer
	code := runCmd([]string{uuid.New().String()}, &stdout, &stderr)
	if code != exitOperational {
		t.Errorf("exit: got %d, want %d", code, exitOperational)
	}
	if !strings.Contains(stderr.String(), "postgres") {
		t.Errorf("err msg: got %q", stderr.String())
	}
}

// ─── newLogger ───────────────────────────────────────────────────────────────

func TestNewLogger_JSONFormat(t *testing.T) {
	t.Setenv("ENGINE_LOG_FORMAT", "json")
	logger := newLogger(&bytes.Buffer{})
	if logger == nil {
		t.Fatal("nil logger")
	}
}

func TestNewLogger_TextFormat(t *testing.T) {
	t.Setenv("ENGINE_LOG_FORMAT", "text")
	logger := newLogger(&bytes.Buffer{})
	if logger == nil {
		t.Fatal("nil logger")
	}
}
