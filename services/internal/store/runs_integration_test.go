package store_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/helmsman/helmsman/internal/store"
)

// Default DSN for local dev (Sprint-1 docker-compose maps host 5433 →
// container 5432). Override with DATABASE_URL.
const defaultDSN = "postgresql://helmsman:helmsman_dev_only_change_me@localhost:5433/helmsman"

// Sprint-1 seed identifiers (scripts/seed.sql) — used to read the demo
// workflow as an existence check.
var (
	seedUserID       = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	seedWorkflowID   = uuid.MustParse("00000000-0000-0000-0000-0000000000a0")
	seedVersionID    = uuid.MustParse("00000000-0000-0000-0000-0000000000b0")
	seedWorkflowName = "Demo: fetch JSON and pass it through"
)

// requireStore opens a *Store against DATABASE_URL or defaultDSN and
// SKIPs the test if Postgres is unreachable (so CI on a fresh runner
// without docker-compose doesn't fail the whole engine suite).
func requireStore(t *testing.T) *store.Store {
	t.Helper()
	dsn := os.Getenv(store.EnvDatabaseURL)
	if dsn == "" {
		dsn = defaultDSN
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Skipf("Postgres unreachable at %s — skipping store integration: %v", dsn, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestLoadWorkflowVersion_LatestAndSpecific(t *testing.T) {
	s := requireStore(t)
	ctx := context.Background()

	// Latest (version == 0).
	wv, err := s.LoadWorkflowVersion(ctx, seedWorkflowID, 0)
	if err != nil {
		t.Fatalf("latest: %v", err)
	}
	if wv.Version != 1 {
		t.Errorf("version: got %d, want 1", wv.Version)
	}
	if wv.WorkflowID != seedWorkflowID {
		t.Errorf("workflow_id: got %v", wv.WorkflowID)
	}
	var dag map[string]any
	if err := json.Unmarshal(wv.DagJSON, &dag); err != nil {
		t.Fatalf("dag json: %v", err)
	}
	if _, ok := dag["nodes"]; !ok {
		t.Errorf("expected nodes in dag, got %v", dag)
	}

	// Specific version.
	wv2, err := s.LoadWorkflowVersion(ctx, seedWorkflowID, 1)
	if err != nil {
		t.Fatalf("v1: %v", err)
	}
	if wv2.ID != seedVersionID {
		t.Errorf("version id: got %v, want %v", wv2.ID, seedVersionID)
	}
}

func TestLoadWorkflowVersion_NotFound(t *testing.T) {
	s := requireStore(t)
	_, err := s.LoadWorkflowVersion(context.Background(), uuid.New(), 0)
	if err != store.ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

// Sprint 7 / S07-02 — runs.trigger_payload round-trips through
// CreateRun + LoadRun. Nil payload remains SQL NULL on the row;
// non-nil bytes are JSON-decodable by the worker processor.
func TestCreateRun_TriggerPayloadRoundTrip(t *testing.T) {
	s := requireStore(t)
	ctx := context.Background()

	cases := []struct {
		name    string
		payload []byte
		wantNil bool
	}{
		{"nil payload becomes SQL NULL", nil, true},
		{"empty bytes also become SQL NULL", []byte{}, true},
		{
			"object payload round-trips verbatim",
			[]byte(`{"body":{"foo":"bar"},"headers":{"x":"y"},"query":{}}`),
			false,
		},
		{"scalar payload round-trips", []byte(`"raw-string"`), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run, _, err := s.CreateRun(ctx, store.CreateRunParams{
				WorkflowID:     seedWorkflowID,
				VersionID:      seedVersionID,
				TriggerType:    store.TriggerWebhook,
				TriggerPayload: tc.payload,
				Nodes:          []store.NodeSpec{{ID: "n1", Type: "trigger.webhook"}},
			})
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			t.Cleanup(func() {
				_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE id = $1`, run.ID)
			})

			loaded, err := s.LoadRun(ctx, run.ID)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if tc.wantNil {
				if len(loaded.TriggerPayload) != 0 {
					t.Errorf("expected nil/empty, got %q", string(loaded.TriggerPayload))
				}
				return
			}
			// Compare semantically — Postgres jsonb may reorder keys
			// or normalise whitespace.
			var got, want any
			if err := json.Unmarshal(loaded.TriggerPayload, &got); err != nil {
				t.Fatalf("unmarshal loaded: %v (raw=%q)", err, string(loaded.TriggerPayload))
			}
			if err := json.Unmarshal(tc.payload, &want); err != nil {
				t.Fatalf("unmarshal want: %v", err)
			}
			if !jsonEqual(got, want) {
				t.Errorf("payload mismatch: got %v, want %v", got, want)
			}
		})
	}
}

// jsonEqual compares two json.Unmarshaled values structurally.
func jsonEqual(a, b any) bool {
	aBytes, _ := json.Marshal(a)
	bBytes, _ := json.Marshal(b)
	return string(aBytes) == string(bBytes)
}

func TestCreateRun_SeedsAllPendingNodes(t *testing.T) {
	s := requireStore(t)
	ctx := context.Background()
	run, nrs, err := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID:  seedWorkflowID,
		VersionID:   seedVersionID,
		TriggerType: store.TriggerManual,
		Nodes: []store.NodeSpec{
			{ID: "n1", Type: "trigger.manual"},
			{ID: "n2", Type: "action.http"},
		},
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE id = $1`, run.ID)
	})

	if run.Status != store.RunRunning {
		t.Errorf("run status: got %q, want running", run.Status)
	}
	if run.StartedAt == nil {
		t.Error("started_at not set")
	}
	if len(nrs) != 2 {
		t.Fatalf("node runs: got %d, want 2", len(nrs))
	}
	for _, nr := range nrs {
		if nr.Status != store.NodePending {
			t.Errorf("node %s: status %q, want pending", nr.NodeID, nr.Status)
		}
		if nr.Attempt != 1 {
			t.Errorf("node %s: attempt %d, want 1", nr.NodeID, nr.Attempt)
		}
	}
}

func TestUpdateNodeRun_RoundTripsStateAndIO(t *testing.T) {
	s := requireStore(t)
	ctx := context.Background()
	run, nrs, err := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID:  seedWorkflowID,
		VersionID:   seedVersionID,
		TriggerType: store.TriggerManual,
		Nodes:       []store.NodeSpec{{ID: "n1", Type: "trigger.manual"}},
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE id = $1`, run.ID)
	})

	first := nrs[0]

	// Transition: pending → running (set started_at).
	if err := s.UpdateNodeRun(ctx, first.ID, store.UpdateNodeRunParams{
		Status:       store.NodeRunning,
		InputJSON:    []byte(`{"input":"x"}`),
		SetStartedAt: true,
	}); err != nil {
		t.Fatalf("running: %v", err)
	}

	// Transition: running → success (set finished_at + output).
	if err := s.UpdateNodeRun(ctx, first.ID, store.UpdateNodeRunParams{
		Status:        store.NodeSuccess,
		OutputJSON:    []byte(`{"out":42}`),
		SetFinishedAt: true,
	}); err != nil {
		t.Fatalf("success: %v", err)
	}

	loaded, err := s.LoadNodeRuns(ctx, run.ID)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("reload: err=%v len=%d", err, len(loaded))
	}
	got := loaded[0]
	if got.Status != store.NodeSuccess {
		t.Errorf("status: got %q", got.Status)
	}
	if string(got.InputJSON) == "" || string(got.OutputJSON) == "" {
		t.Errorf("io: input=%s output=%s", got.InputJSON, got.OutputJSON)
	}
	if got.StartedAt == nil || got.FinishedAt == nil {
		t.Errorf("timestamps: started=%v finished=%v", got.StartedAt, got.FinishedAt)
	}
}

func TestUpdateNodeRun_NotFound(t *testing.T) {
	s := requireStore(t)
	err := s.UpdateNodeRun(context.Background(), uuid.New(), store.UpdateNodeRunParams{
		Status: store.NodeSuccess,
	})
	if err != store.ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestFinishRun_SetsTerminalStatus(t *testing.T) {
	s := requireStore(t)
	ctx := context.Background()
	run, _, err := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID:  seedWorkflowID,
		VersionID:   seedVersionID,
		TriggerType: store.TriggerManual,
		Nodes:       []store.NodeSpec{{ID: "n1", Type: "trigger.manual"}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE id = $1`, run.ID)
	})

	if err := s.FinishRun(ctx, run.ID, store.RunFailed, "boom"); err != nil {
		t.Fatalf("finish: %v", err)
	}

	r, err := s.LoadRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if r.Status != store.RunFailed {
		t.Errorf("status: got %q", r.Status)
	}
	if r.Error != "boom" {
		t.Errorf("error: got %q", r.Error)
	}
	if r.FinishedAt == nil {
		t.Error("finished_at not set")
	}
}

func TestFinishRun_NotFound(t *testing.T) {
	s := requireStore(t)
	err := s.FinishRun(context.Background(), uuid.New(), store.RunSuccess, "")
	if err != store.ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestSeedFixturesPresent(t *testing.T) {
	s := requireStore(t)
	var name string
	if err := s.DB().QueryRowContext(context.Background(),
		`SELECT name FROM workflows WHERE id = $1`, seedWorkflowID,
	).Scan(&name); err != nil {
		t.Fatalf("query: %v — is the Sprint-1 seed loaded? (`make seed`)", err)
	}
	if name != seedWorkflowName {
		t.Errorf("workflow name: got %q, want %q", name, seedWorkflowName)
	}
	var userExists bool
	if err := s.DB().QueryRowContext(context.Background(),
		`SELECT EXISTS(SELECT 1 FROM users WHERE id = $1)`, seedUserID,
	).Scan(&userExists); err != nil {
		t.Fatalf("query user: %v", err)
	}
	if !userExists {
		t.Error("seed user not present")
	}
}
