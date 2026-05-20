package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestDlqCmd_NoArgsExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := dlqCmd(nil, &stdout, &stderr); code != exitInvalidConfig {
		t.Errorf("exit: got %d, want %d", code, exitInvalidConfig)
	}
	if !strings.Contains(stderr.String(), "usage: engine dlq") {
		t.Errorf("expected usage on stderr, got %q", stderr.String())
	}
}

func TestDlqCmd_UnknownSubcommandExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := dlqCmd([]string{"bogus"}, &stdout, &stderr); code != exitInvalidConfig {
		t.Errorf("exit: got %d", code)
	}
	if !strings.Contains(stderr.String(), `unknown subcommand "bogus"`) {
		t.Errorf("expected unknown-subcommand error, got %q", stderr.String())
	}
}

func TestDlqInspect_NoRedisURLExitsOperational(t *testing.T) {
	t.Setenv("REDIS_URL", "")
	var stdout, stderr bytes.Buffer
	if code := dlqInspect(nil, &stdout, &stderr); code != exitOperational {
		t.Errorf("exit: got %d, want %d", code, exitOperational)
	}
	if !strings.Contains(stderr.String(), "redis") {
		t.Errorf("expected redis error, got %q", stderr.String())
	}
}

func TestDlqInspect_BadLimitFlagExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := dlqInspect([]string{"--limit", "not-a-number"}, &stdout, &stderr); code != exitInvalidConfig {
		t.Errorf("exit: got %d", code)
	}
}
