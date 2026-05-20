package dag

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ValidationError describes a single reason a DAG was rejected. Multiple
// problems may exist on one input; ParseAndValidate accumulates them all
// instead of stopping at the first.
type ValidationError struct {
	// Code is a stable machine-readable identifier ("CYCLE", "UNKNOWN_TYPE", …).
	Code string
	// Message is a human-readable summary suitable for surfacing to a user.
	Message string
	// Nodes is the offending node IDs when the error is node-scoped.
	Nodes []string
	// Path is the JSON pointer / dotted path when the error is field-scoped
	// (e.g., from the JSON Schema validator).
	Path string
}

func (v ValidationError) Error() string { return v.Code + ": " + v.Message }

// ValidationErrors is a slice of ValidationError that satisfies the error
// interface so callers can use the standard error-returning idiom.
type ValidationErrors []ValidationError

func (es ValidationErrors) Error() string {
	switch len(es) {
	case 0:
		return "<no validation errors>"
	case 1:
		return es[0].Error()
	default:
		parts := make([]string, len(es))
		for i, e := range es {
			parts[i] = e.Error()
		}
		return fmt.Sprintf("%d validation errors: %s", len(es), strings.Join(parts, "; "))
	}
}

// Validation-error codes. Stable strings; consumed by the gateway-facing
// error formatter in S04-09 and later by the live-view UI in Sprint 10.
const (
	CodeShape       = "SHAPE"        // JSON Schema rejection
	CodeJSON        = "INVALID_JSON" // raw bytes wouldn't even unmarshal
	CodeDuplicateID = "DUPLICATE_ID"
	CodeUnknownType = "UNKNOWN_TYPE"
	CodeDangleEdge  = "DANGLING_EDGE"
	CodeSelfLoop    = "SELF_LOOP"
	CodeCycle       = "CYCLE"
)

// ParseAndValidate is the canonical engine entry point: it takes the raw
// bytes from `workflow_versions.dag_json` and returns either a fully-valid
// in-memory *Dag, or a ValidationErrors describing everything wrong with it.
//
// Validation order:
//  1. JSON unmarshal — fail fast with INVALID_JSON if even shape parsing fails.
//  2. JSON Schema (the shared-types artifact) — catches missing fields, wrong types,
//     bad patterns. Reports SHAPE errors per offending path.
//  3. Duplicate node IDs.
//  4. Unknown node-type names (against the engine registry).
//  5. Dangling edges (source or target not in the node set).
//  6. Self-loops + larger cycles.
//
// All accumulated errors are returned together so a UI can highlight every
// offender at once rather than playing whack-a-mole.
func ParseAndValidate(raw []byte) (*Dag, error) {
	// 1) Cheap shape parse to give an early-out for total garbage.
	var d Dag
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, ValidationErrors{{
			Code:    CodeJSON,
			Message: "could not unmarshal DAG JSON: " + err.Error(),
		}}
	}

	// 2) JSON Schema validation against the shared-types artifact.
	schemaErrs, schemaLoadErr := validateAgainstSchema(raw)
	if schemaLoadErr != nil {
		// Schema artifact missing → return that as a single operational error
		// (NOT a validation error) so callers can distinguish "your DAG is bad"
		// from "the engine isn't built right".
		return nil, schemaLoadErr
	}

	errs := append(ValidationErrors{}, schemaErrs...)

	// If the shape was so broken that the schema check failed, downstream checks
	// on the unmarshaled Dag would just produce duplicate noise. Bail early.
	if len(errs) > 0 {
		return nil, errs
	}

	// 3) Duplicate node IDs.
	seen := make(map[string]struct{}, len(d.Nodes))
	dupes := map[string]struct{}{}
	for _, n := range d.Nodes {
		if _, ok := seen[n.ID]; ok {
			dupes[n.ID] = struct{}{}
		}
		seen[n.ID] = struct{}{}
	}
	for id := range dupes {
		errs = append(errs, ValidationError{
			Code:    CodeDuplicateID,
			Message: "duplicate node id " + id,
			Nodes:   []string{id},
		})
	}

	// 4) Unknown node-type names.
	for _, n := range d.Nodes {
		if !IsKnownNodeType(n.Type) {
			errs = append(errs, ValidationError{
				Code:    CodeUnknownType,
				Message: fmt.Sprintf("unknown node type %q on node %s", n.Type, n.ID),
				Nodes:   []string{n.ID},
			})
		}
	}

	// 5) Dangling edges.
	for i, e := range d.Edges {
		_, srcOK := seen[e.Source]
		_, dstOK := seen[e.Target]
		if !srcOK || !dstOK {
			missing := make([]string, 0, 2)
			if !srcOK {
				missing = append(missing, e.Source)
			}
			if !dstOK {
				missing = append(missing, e.Target)
			}
			errs = append(errs, ValidationError{
				Code: CodeDangleEdge,
				Message: fmt.Sprintf(
					"edge %d references unknown node(s): %s",
					i, strings.Join(missing, ", "),
				),
				Nodes: missing,
			})
		}
	}

	// 6) Cycle detection. Skip if duplicates/dangling already noisy — cycle
	// detection on a malformed graph would just compound errors.
	if len(errs) == 0 {
		if ce := DetectCycle(&d); ce != nil {
			code := CodeCycle
			if len(ce.Cycle) == 1 {
				code = CodeSelfLoop
			}
			errs = append(errs, ValidationError{
				Code:    code,
				Message: ce.Error(),
				Nodes:   ce.Cycle,
			})
		}
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return &d, nil
}

// validateAgainstSchema returns a slice of ValidationError when the input
// fails the shared-types JSON Schema. The second return value is non-nil
// only when the schema artifact itself couldn't be loaded — an
// operational, not user-facing, error.
func validateAgainstSchema(raw []byte) (ValidationErrors, error) {
	sc, err := LoadDAGSchema()
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return ValidationErrors{{
			Code:    CodeJSON,
			Message: "could not unmarshal DAG JSON for schema check: " + err.Error(),
		}}, nil
	}
	if err := sc.Validate(doc); err != nil {
		var verr *jsonschema.ValidationError
		if errors.As(err, &verr) {
			out := make(ValidationErrors, 0, 4)
			collectSchemaErrors(verr, &out)
			if len(out) == 0 {
				// Defensive: the wrapper said failure but no leaf errors surfaced.
				out = append(out, ValidationError{
					Code:    CodeShape,
					Message: verr.Error(),
				})
			}
			return out, nil
		}
		return ValidationErrors{{
			Code:    CodeShape,
			Message: err.Error(),
		}}, nil
	}
	return nil, nil
}

// collectSchemaErrors flattens the v6 ValidationError tree into leaf entries.
// Leaves (no Causes) are the actually-failing assertions; intermediate nodes
// are just aggregation. This mirrors jsonschema/v6's recommended pattern for
// generating user-facing errors.
func collectSchemaErrors(v *jsonschema.ValidationError, out *ValidationErrors) {
	if len(v.Causes) == 0 {
		*out = append(*out, ValidationError{
			Code:    CodeShape,
			Message: v.Error(),
			Path:    formatInstancePath(v.InstanceLocation),
		})
		return
	}
	for _, c := range v.Causes {
		collectSchemaErrors(c, out)
	}
}

func formatInstancePath(loc []string) string {
	if len(loc) == 0 {
		return ""
	}
	return "/" + strings.Join(loc, "/")
}
