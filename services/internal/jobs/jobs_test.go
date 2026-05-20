package jobs_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/jobs"
)

func TestNew_StampsSchemaVersion(t *testing.T) {
	j := jobs.New(uuid.New(), "n1", 1)
	if j.SchemaVersion != jobs.SchemaVersion {
		t.Errorf("schema version: got %d, want %d", j.SchemaVersion, jobs.SchemaVersion)
	}
}

func TestMarshalUnmarshal_RoundTrip(t *testing.T) {
	in := jobs.New(uuid.New(), "n2", 3)
	b, err := in.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	out, err := jobs.Unmarshal(b)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out != in {
		t.Errorf("round-trip mismatch: got %+v want %+v", out, in)
	}
}

func TestMarshal_RejectsEmptyFields(t *testing.T) {
	cases := []struct {
		name string
		job  jobs.Job
	}{
		{"nil run_id", jobs.Job{NodeID: "n1", Attempt: 1}},
		{"empty node_id", jobs.Job{RunID: uuid.New(), Attempt: 1}},
		{"attempt zero", jobs.Job{RunID: uuid.New(), NodeID: "n1", Attempt: 0}},
		{"attempt negative", jobs.Job{RunID: uuid.New(), NodeID: "n1", Attempt: -1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := c.job.Marshal(); err == nil {
				t.Errorf("expected error for %s", c.name)
			}
		})
	}
}

func TestUnmarshal_RejectsMalformedJSON(t *testing.T) {
	_, err := jobs.Unmarshal([]byte("{not json"))
	if err == nil {
		t.Fatal("expected error for bad JSON")
	}
}

func TestUnmarshal_UnknownSchemaVersionIsSentinel(t *testing.T) {
	// Forge a wire message claiming a future schema version. Worker
	// should sentinel-detect + DLQ; never crash.
	future := `{"v":999,"run_id":"00000000-0000-0000-0000-000000000001","node_id":"n1","attempt":1}`
	_, err := jobs.Unmarshal([]byte(future))
	if !errors.Is(err, jobs.ErrUnknownVersion) {
		t.Errorf("expected ErrUnknownVersion, got %v", err)
	}
}

func TestUnmarshal_RejectsIncompleteJob(t *testing.T) {
	// Valid JSON, valid schema version, but missing required fields.
	cases := []string{
		`{"v":1,"node_id":"n1","attempt":1}`,                                           // no run_id
		`{"v":1,"run_id":"00000000-0000-0000-0000-000000000001","attempt":1}`,           // no node_id
		`{"v":1,"run_id":"00000000-0000-0000-0000-000000000001","node_id":"n1"}`,        // no attempt
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			_, err := jobs.Unmarshal([]byte(raw))
			if err == nil || !strings.Contains(err.Error(), "incomplete") {
				t.Errorf("expected 'incomplete' error, got %v", err)
			}
		})
	}
}
