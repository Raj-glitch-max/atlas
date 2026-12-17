// Package atlas is a zero-dependency Go client for the Atlas Server.
//
// Atlas issues and verifies offline-verifiable, attenuable delegation tokens
// bound to SPIFFE workload identity. This client talks to cmd/atlas-server over
// HTTP using only the standard library, so importing it pulls in no third-party
// dependencies. The API mirrors the Python and TypeScript SDKs.
//
//	c := atlas.New("http://127.0.0.1:8087")
//	g, err := c.Issue(ctx, atlas.IssueParams{
//		Principal: "spiffe://domain-a.test/workload/payments-api",
//		Delegate:  "spiffe://domain-b.test/agent/booking-worker",
//		Scope:     []string{"read:orders", "write:audit"},
//		TTL:       time.Hour,
//	})
//	res, err := c.Verify(ctx, g.Record)   // res.Decision == atlas.Accept
//	err = c.Revoke(ctx, g.Instance)       // now Verify -> atlas.Reject
package atlas

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Decision is a verification verdict.
type Decision string

const (
	Accept       Decision = "accept"
	Reject       Decision = "reject"
	Inconclusive Decision = "inconclusive"
)

// Error is returned when the server responds with an error or is unreachable.
type Error struct {
	Status  int // HTTP status (0 if the request never completed)
	Message string
	Refused bool // true when issuance was refused by policy/attenuation (422)
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("atlas: %d: %s", e.Status, e.Message)
	}
	return "atlas: " + e.Message
}

// IsUnauthorized reports whether the server rejected credentials (401).
func (e *Error) IsUnauthorized() bool { return e.Status == http.StatusUnauthorized }

// IsRateLimited reports whether the server rate-limited the request (429).
func (e *Error) IsRateLimited() bool { return e.Status == http.StatusTooManyRequests }

// IsRefused reports whether issuance was refused by attenuation/policy (422).
func (e *Error) IsRefused() bool { return e.Status == http.StatusUnprocessableEntity || e.Refused }

// IsNotFound reports whether the requested resource does not exist (404).
func (e *Error) IsNotFound() bool { return e.Status == http.StatusNotFound }

// Grant is the result of Issue.
type Grant struct {
	Record    string    `json:"record"`
	Instance  string    `json:"instance"`
	Principal string    `json:"principal"`
	Delegate  string    `json:"delegate"`
	Scope     []string  `json:"scope"`
	IssuedAt  time.Time `json:"issuedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// TraceEntry is one line of the decision trace.
type TraceEntry struct {
	Check   string `json:"check"`
	Outcome string `json:"outcome"`
	Cause   string `json:"cause"`
	Detail  string `json:"detail,omitempty"`
}

// VerifyResult is the outcome of Verify.
type VerifyResult struct {
	Decision      Decision     `json:"decision"`
	Accept        bool         `json:"accept"`
	Causes        []string     `json:"causes"`
	Trace         []TraceEntry `json:"trace"`
	LatencyMicros int64        `json:"latencyMicros"`
}

// IssueParams are the arguments to Issue.
type IssueParams struct {
	Principal string
	Delegate  string
	Scope     []string
	TTL       time.Duration // defaults to 1h when zero
}

// Client is a thin HTTP client for the Atlas Server. The zero value is not
// usable; construct one with New.
type Client struct {
	base       string
	apiKey     string
	sessionID  string
	retries    int
	retryDelay time.Duration
	http       *http.Client
}

// Option configures a Client.
type Option func(*Client)

// WithAPIKey sets the bearer token sent on mutating requests.
func WithAPIKey(key string) Option { return func(c *Client) { c.apiKey = key } }

// WithSessionID sets the X-Atlas-Session header for isolated sandbox sessions.
func WithSessionID(id string) Option { return func(c *Client) { c.sessionID = id } }

// WithRetries enables bounded retries on transient network or 5xx server
// errors. Client errors (4xx) are never retried.
func WithRetries(maxRetries int, baseDelay time.Duration) Option {
	return func(c *Client) {
		if maxRetries < 0 {
			maxRetries = 0
		}
		if baseDelay <= 0 {
			baseDelay = 50 * time.Millisecond
		}
		c.retries = maxRetries
		c.retryDelay = baseDelay
	}
}

// WithAPIKeyFromEnv sets the bearer token from the ATLAS_API_KEY environment variable.
// If the env var is not set, this is a no-op (the caller can still provide a key via WithAPIKey).
func WithAPIKeyFromEnv() Option {
	return func(c *Client) {
		if c.apiKey == "" {
			c.apiKey = os.Getenv("ATLAS_API_KEY")
		}
	}
}

// WithHTTPClient supplies a custom *http.Client (timeouts, transport, TLS).
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }

// New returns a client for the server at baseURL. If baseURL is empty, it reads
// ATLAS_API from the environment and falls back to http://127.0.0.1:8087.
// ATLAS_API_KEY is used as the default bearer token unless overridden by WithAPIKey.
func New(baseURL string, opts ...Option) *Client {
	if baseURL == "" {
		baseURL = os.Getenv("ATLAS_API")
	}
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8087"
	}
	c := &Client{
		base:   strings.TrimRight(baseURL, "/"),
		apiKey: os.Getenv("ATLAS_API_KEY"),
		http:   &http.Client{Timeout: 8 * time.Second},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return &Error{Message: "encode request: " + err.Error()}
		}
	}
	attempts := 1 + c.retries
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			delay := c.retryDelay << (attempt - 1)
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return &Error{Message: ctx.Err().Error()}
			case <-t.C:
			}
		}
		err := c.doOnce(ctx, method, path, payload, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if ae, ok := err.(*Error); ok && ae.Status >= 400 && ae.Status < 500 {
			return err // never retry 4xx
		}
		if ctx.Err() != nil {
			return err
		}
	}
	return lastErr
}

func (c *Client) doOnce(ctx context.Context, method, path string, payload []byte, out any) error {
	var rdr io.Reader
	if payload != nil {
		rdr = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return &Error{Message: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	if c.sessionID != "" {
		req.Header.Set("X-Atlas-Session", c.sessionID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return &Error{Message: fmt.Sprintf("unreachable at %s (%v)", c.base, err)}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		msg := string(raw)
		var e struct {
			Error   string `json:"error"`
			Refused bool   `json:"refused"`
		}
		refused := false
		if json.Unmarshal(raw, &e) == nil {
			if e.Error != "" {
				msg = e.Error
			}
			refused = e.Refused
		}
		return &Error{Status: resp.StatusCode, Message: msg, Refused: refused}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return &Error{Message: "decode response: " + err.Error()}
		}
	}
	return nil
}

// Health reports whether the server is reachable and healthy; it never errors.
func (c *Client) Health(ctx context.Context) bool {
	var r struct {
		Status string `json:"status"`
	}
	return c.call(ctx, http.MethodGet, "/health", nil, &r) == nil && r.Status == "ok"
}

// Ready reports orchestrator readiness (a fresh revocation snapshot is held).
func (c *Client) Ready(ctx context.Context) bool {
	var r struct {
		Ready bool `json:"ready"`
	}
	return c.call(ctx, http.MethodGet, "/readyz", nil, &r) == nil && r.Ready
}

// Version returns server + trust-domain metadata.
func (c *Client) Version(ctx context.Context) (map[string]any, error) {
	var r map[string]any
	return r, c.call(ctx, http.MethodGet, "/version", nil, &r)
}

// Issue mints a scoped, expiring, revocable delegation.
func (c *Client) Issue(ctx context.Context, p IssueParams) (*Grant, error) {
	ttl := p.TTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	var g Grant
	err := c.call(ctx, http.MethodPost, "/issue", map[string]any{
		"principal":  p.Principal,
		"delegate":   p.Delegate,
		"scope":      p.Scope,
		"ttlSeconds": int(ttl.Seconds()),
	}, &g)
	if err != nil {
		return nil, err
	}
	return &g, nil
}

// Verify runs the five-check verification against a presented record.
func (c *Client) Verify(ctx context.Context, record string) (*VerifyResult, error) {
	var v VerifyResult
	if err := c.call(ctx, http.MethodPost, "/verify", map[string]any{"record": record}, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// Revoke revokes a delegation instance.
func (c *Client) Revoke(ctx context.Context, instance string) error {
	return c.call(ctx, http.MethodPost, "/revoke", map[string]any{"instance": instance}, nil)
}

// Delegations lists the known delegations.
func (c *Client) Delegations(ctx context.Context) ([]map[string]any, error) {
	var r struct {
		Delegations []map[string]any `json:"delegations"`
	}
	return r.Delegations, c.call(ctx, http.MethodGet, "/delegations", nil, &r)
}

// Audit returns up to limit recent audit events.
func (c *Client) Audit(ctx context.Context, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	var r struct {
		Events []map[string]any `json:"events"`
	}
	return r.Events, c.call(ctx, http.MethodGet, "/audit?limit="+strconv.Itoa(limit), nil, &r)
}

// Graph returns the trust graph (edges).
func (c *Client) Graph(ctx context.Context) (map[string]any, error) {
	var r map[string]any
	return r, c.call(ctx, http.MethodGet, "/graph", nil, &r)
}

// Stats returns the JSON metrics view.
func (c *Client) Stats(ctx context.Context) (map[string]any, error) {
	var r map[string]any
	return r, c.call(ctx, http.MethodGet, "/stats", nil, &r)
}

// StatsTyped returns the typed metrics summary from GET /stats.
func (c *Client) StatsTyped(ctx context.Context) (*StatsSummary, error) {
	var r StatsSummary
	return &r, c.call(ctx, http.MethodGet, "/stats", nil, &r)
}

// Bundle exports the relying-party trust bundle from GET /bundle.
func (c *Client) Bundle(ctx context.Context) (*TrustBundle, error) {
	var b TrustBundle
	return &b, c.call(ctx, http.MethodGet, "/bundle", nil, &b)
}

// DelegationByID fetches a single delegation by instance id.
func (c *Client) DelegationByID(ctx context.Context, instance string) (*Delegation, error) {
	var d Delegation
	return &d, c.call(ctx, http.MethodGet, "/delegations/"+url.PathEscape(instance), nil, &d)
}

// Activity returns anonymized cross-session instance activity counts.
func (c *Client) Activity(ctx context.Context) (*ActivitySummary, error) {
	var a ActivitySummary
	return &a, c.call(ctx, http.MethodGet, "/activity", nil, &a)
}

// CreateSession mints a new isolated sandbox session id from POST /session.
func (c *Client) CreateSession(ctx context.Context) (*SessionInfo, error) {
	var s SessionInfo
	return &s, c.call(ctx, http.MethodPost, "/session", nil, &s)
}
