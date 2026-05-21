package exec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// EnvAllowPrivateHTTP, when set to "true", disables the RFC-1918 /
// loopback / link-local destination guard on the `action.http` executor.
// Engine tests (httptest servers on 127.0.0.1) enable it; production
// deployments leave it off so a malicious workflow can't pivot through
// the engine into private infrastructure.
const EnvAllowPrivateHTTP = "ENGINE_ALLOW_PRIVATE_HTTP"

// ActionHTTP is the executor for the `action.http` node type. It makes
// an outbound HTTP request per the node config and returns a structured
// response Output.
type ActionHTTP struct {
	client            *http.Client
	allowPrivateHosts bool
}

// NewActionHTTP returns an executor backed by the supplied client. Pass
// nil to use http.DefaultClient. The private-host guard is read from
// the EnvAllowPrivateHTTP env variable at construction time.
func NewActionHTTP(c *http.Client) *ActionHTTP {
	if c == nil {
		c = &http.Client{}
	}
	return &ActionHTTP{
		client:            c,
		allowPrivateHosts: strings.EqualFold(os.Getenv(EnvAllowPrivateHTTP), "true"),
	}
}

// Execute resolves templates in the node's config (handled by the runner
// before calling Execute — this method assumes Config is already
// concrete), validates the URL, applies the timeout, and issues the
// request. Returns:
//
//	Output{
//	  "status":  int,
//	  "headers": map[string][]string,
//	  "body":    parsed JSON | string,
//	}
//
// Error classification:
//
//	•  4xx response or config error → permanent (retry won't help).
//	•  5xx response, network error, timeout → transient (Sprint 6 retries).
func (a *ActionHTTP) Execute(ctx context.Context, node NodeView, _ Inputs) (Output, error) {
	method, _ := node.Config["method"].(string)
	urlStr, _ := node.Config["url"].(string)
	if method == "" || urlStr == "" {
		return nil, Permanentf(ClassConfig, "action.http node %q: missing required 'method' or 'url'", node.ID)
	}

	u, err := url.Parse(urlStr)
	if err != nil {
		return nil, Permanentf(ClassConfig, "action.http node %q: invalid url %q: %v", node.ID, urlStr, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, Permanentf(ClassConfig, "action.http node %q: unsupported scheme %q", node.ID, u.Scheme)
	}
	if !a.allowPrivateHosts {
		if reason := destinationIsPrivate(u.Host); reason != "" {
			return nil, Permanentf(ClassConfig,
				"action.http node %q: destination %q is private (%s); "+
					"set ENGINE_ALLOW_PRIVATE_HTTP=true to override (intended for tests)",
				node.ID, u.Host, reason,
			)
		}
	}

	timeoutMs := 15_000
	if v, ok := node.Config["timeoutMs"].(float64); ok && v > 0 {
		timeoutMs = int(v)
	}
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	var bodyReader io.Reader
	if raw, ok := node.Config["body"]; ok && raw != nil {
		// JSON-encode whatever body shape was supplied.
		buf, err := json.Marshal(raw)
		if err != nil {
			return nil, Permanentf(ClassConfig, "action.http node %q: body marshal: %v", node.ID, err)
		}
		bodyReader = bytes.NewReader(buf)
	}

	req, err := http.NewRequestWithContext(reqCtx, strings.ToUpper(method), urlStr, bodyReader)
	if err != nil {
		return nil, Permanentf(ClassConfig, "action.http node %q: build request: %v", node.ID, err)
	}
	if bodyReader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if headers, ok := node.Config["headers"].(map[string]any); ok {
		for k, v := range headers {
			if s, ok := v.(string); ok {
				req.Header.Set(k, s)
			}
		}
	}

	resp, err := a.client.Do(req)
	if err != nil {
		// User cancel (S06-06 propagates this via execCtx) → permanent.
		// Per-attempt timeout → transient (retry might catch a faster
		// upstream window). Anything else (DNS, connection-refused,
		// TLS handshake, read-after-headers) → transient network.
		switch {
		case errors.Is(err, context.Canceled):
			return nil, Permanent(ClassCancelled, fmt.Errorf("action.http node %q: cancelled: %w", node.ID, err))
		case errors.Is(err, context.DeadlineExceeded):
			return nil, Transient(ClassTimeout, fmt.Errorf("action.http node %q: request timeout: %w", node.ID, err))
		default:
			return nil, Transient(ClassNetwork, fmt.Errorf("action.http node %q: request failed: %w", node.ID, err))
		}
	}
	defer resp.Body.Close() //nolint:errcheck // response body close

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		// Mid-read failure — usually a server hangup; classify as
		// network so the retry policy gets a shot.
		return nil, Transient(ClassNetwork, fmt.Errorf("action.http node %q: read response: %w", node.ID, err))
	}

	out := Output{
		"status":  resp.StatusCode,
		"headers": map[string][]string(resp.Header),
		"body":    decodeBody(respBody, resp.Header.Get("Content-Type")),
	}

	switch {
	case resp.StatusCode >= 500:
		return out, Transientf(ClassHTTP5xx,
			"action.http node %q: server error %d", node.ID, resp.StatusCode,
		)
	case resp.StatusCode >= 400:
		return out, Permanentf(ClassHTTP4xx,
			"action.http node %q: client error %d", node.ID, resp.StatusCode,
		)
	default:
		return out, nil
	}
}

// decodeBody returns the parsed JSON value if Content-Type advertises
// JSON and the body actually parses as JSON; otherwise the raw string.
// Returning a typed value lets downstream nodes index into the body
// via templates without an explicit "parse" step.
func decodeBody(body []byte, contentType string) any {
	if len(body) == 0 {
		return ""
	}
	if !strings.Contains(strings.ToLower(contentType), "json") {
		return string(body)
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return string(body)
	}
	return v
}

// destinationIsPrivate returns a non-empty reason string when host (which
// may include a port) resolves to a loopback, private, link-local, or
// unspecified address. host with a non-IP literal (a DNS name) is
// treated as non-private — we can't be sure without resolving, and
// engine deployments behind firewalls handle DNS-based egress separately.
func destinationIsPrivate(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	// Strip IPv6 brackets if present.
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if strings.EqualFold(host, "localhost") {
		return "loopback (localhost)"
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	switch {
	case ip.IsLoopback():
		return "loopback"
	case ip.IsPrivate():
		return "RFC 1918 / RFC 4193"
	case ip.IsLinkLocalUnicast():
		return "link-local"
	case ip.IsUnspecified():
		return "unspecified (0.0.0.0)"
	}
	return ""
}

// Compile-time sanity check that ActionHTTP implements Executor.
var _ Executor = (*ActionHTTP)(nil)
