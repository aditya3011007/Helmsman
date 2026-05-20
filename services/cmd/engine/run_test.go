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

	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/runner"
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

func TestPrintNodeLine_Success(t *testing.T) {
	var buf bytes.Buffer
	printNodeLine(&buf, runner.NodeResult{
		NodeID: "n1", NodeType: "trigger.manual", Duration: 7 * time.Millisecond,
		Output: exec.Output{"ok": true},
	})
	out := buf.String()
	if !strings.Contains(out, "✓ n1 trigger.manual ok") || !strings.Contains(out, "7ms") {
		t.Errorf("unexpected line: %q", out)
	}
}

func TestPrintNodeLine_Failure(t *testing.T) {
	var buf bytes.Buffer
	printNodeLine(&buf, runner.NodeResult{
		NodeID: "n2", NodeType: "action.http", Duration: 250 * time.Millisecond,
		Error: exec.Permanentf("boom"),
	})
	out := buf.String()
	if !strings.Contains(out, "✗ n2 action.http failed") {
		t.Errorf("expected ✗ failed line, got %q", out)
	}
	if !strings.Contains(out, "boom") {
		t.Errorf("expected error message, got %q", out)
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
