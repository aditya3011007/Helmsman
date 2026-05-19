package exec

import (
	"fmt"
	"regexp"
	"strings"
)

// Templating: a node's config may contain template references of the form
// `{{<nodeId>.<field>(.<subfield>)*}}` that the engine resolves at run time
// against the outputs of upstream nodes. This implementation mirrors
// packages/shared-types/src/templating.ts byte-for-byte (same regexes,
// same edge cases) so the gateway-side validator and the engine-side
// resolver agree on what's a legal template. See ADR-011.

// templateToken matches an outermost `{{ ... }}` pair. Body is captured.
// Permissive at the boundary; the inner regex below enforces shape.
var templateToken = regexp.MustCompile(`\{\{([^{}]*)\}\}`)

// templateInner enforces the shape inside the braces:
//
//	identifier '.' identifier ('.' identifier)+
//
// where identifier = [A-Za-z_][A-Za-z0-9_]*. Whitespace around the
// expression is allowed (mirrors the TS contract).
var templateInner = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)(?:\.[A-Za-z_][A-Za-z0-9_]*)+\s*$`)

// ParsedTemplate describes one `{{...}}` occurrence.
type ParsedTemplate struct {
	Raw    string   // the substring including the braces
	NodeID string   // first segment
	Path   []string // segments after the node id (always len ≥ 1)
}

// ParseTemplates returns one ParsedTemplate per `{{...}}` in input.
// Returns ("", nil) when input has no templates. Returns an error
// when any token is structurally malformed.
func ParseTemplates(input string) ([]ParsedTemplate, error) {
	matches := templateToken.FindAllStringSubmatchIndex(input, -1)
	if len(matches) == 0 {
		return nil, nil
	}
	out := make([]ParsedTemplate, 0, len(matches))
	for _, m := range matches {
		raw := input[m[0]:m[1]]
		inner := input[m[2]:m[3]]
		if !templateInner.MatchString(inner) {
			return nil, fmt.Errorf("malformed template %q", raw)
		}
		segs := strings.Split(strings.TrimSpace(inner), ".")
		// templateInner guarantees ≥ 2 segments.
		out = append(out, ParsedTemplate{
			Raw:    raw,
			NodeID: segs[0],
			Path:   append([]string(nil), segs[1:]...),
		})
	}
	return out, nil
}

// CollectTemplates walks an arbitrary JSON-like value (map / slice /
// scalar) and returns every template found in any string leaf. Returns
// an error if any string contains a malformed template.
func CollectTemplates(value any) ([]ParsedTemplate, error) {
	var out []ParsedTemplate
	if err := walkTemplates(value, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func walkTemplates(value any, out *[]ParsedTemplate) error {
	switch v := value.(type) {
	case string:
		got, err := ParseTemplates(v)
		if err != nil {
			return err
		}
		*out = append(*out, got...)
	case []any:
		for _, item := range v {
			if err := walkTemplates(item, out); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, item := range v {
			if err := walkTemplates(item, out); err != nil {
				return err
			}
		}
	}
	// Other scalars (number, bool, nil) carry no templates — skip silently.
	return nil
}

// ResolveString resolves all template references in s against inputs.
//
//	•  If s consists of exactly one template token (possibly with
//	   surrounding whitespace), the upstream value is returned with its
//	   original type preserved: `{{n.body}}` evaluating to a JSON object
//	   returns the object, not its string form. This is critical for
//	   downstream nodes that consume structured upstream output.
//	•  Otherwise the result is a string built by replacing each token
//	   with `fmt.Sprint` of its resolved value (concatenation semantics).
//
// Returns an error when a referenced node id is absent from inputs, when
// a path doesn't resolve, or when the template is structurally malformed.
func ResolveString(s string, inputs Inputs) (any, error) {
	tokens, err := ParseTemplates(s)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return s, nil
	}

	// Type-preserving fast path: whole-string single-token reference.
	trimmed := strings.TrimSpace(s)
	if len(tokens) == 1 && trimmed == tokens[0].Raw {
		return resolveOne(tokens[0], inputs)
	}

	// Interpolation path: stringify each resolution and splice in.
	out := s
	for _, t := range tokens {
		val, err := resolveOne(t, inputs)
		if err != nil {
			return nil, err
		}
		out = strings.ReplaceAll(out, t.Raw, fmt.Sprint(val))
	}
	return out, nil
}

// ResolveValue recursively walks an arbitrary JSON-like value, resolving
// every string-typed leaf via ResolveString and returning a new tree
// with substituted values. Maps and slices are copied; the original is
// not mutated.
func ResolveValue(value any, inputs Inputs) (any, error) {
	switch v := value.(type) {
	case string:
		return ResolveString(v, inputs)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			r, err := ResolveValue(item, inputs)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			r, err := ResolveValue(item, inputs)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	default:
		return v, nil // numbers, booleans, nil — pass through
	}
}

// resolveOne resolves a single ParsedTemplate against inputs by walking
// the path. Inputs[NodeID] is the Output map from the upstream node;
// the path is traversed key-by-key through nested maps. Slices are
// addressable by string indices (e.g. `{{n.items.0.title}}` is NOT
// supported — see ADR-011: deliberate parity with the TS grammar).
func resolveOne(t ParsedTemplate, inputs Inputs) (any, error) {
	src, ok := inputs[t.NodeID]
	if !ok {
		return nil, fmt.Errorf("template %s: no upstream node %q in inputs", t.Raw, t.NodeID)
	}
	var cur any = (map[string]any)(src)
	for i, seg := range t.Path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf(
				"template %s: cannot index %T at .%s (path so far: %s)",
				t.Raw, cur, seg, strings.Join(t.Path[:i], "."),
			)
		}
		next, ok := m[seg]
		if !ok {
			return nil, fmt.Errorf(
				"template %s: no field %q in node %q output (path so far: %s)",
				t.Raw, seg, t.NodeID, strings.Join(t.Path[:i+1], "."),
			)
		}
		cur = next
	}
	return cur, nil
}
