package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// atlasTools defines the MCP tool surface. Descriptions are written for an
// agent deciding when to call each one.
func atlasTools() []tool {
	return []tool{
		{
			Name:        "atlas_issue",
			Description: "Issue an offline-verifiable delegation from a principal to a delegate, scoped to a set of capabilities. The delegate may only be granted a subset of what the principal holds (attenuation); over-scope requests are refused. Returns the signed record (a compact JWS the delegate presents) and its instance id (used to revoke it).",
			Schema: json.RawMessage(`{"type":"object","properties":{
				"principal":{"type":"string","description":"SPIFFE ID delegating authority, e.g. spiffe://domain-a.test/workload/payments-api"},
				"delegate":{"type":"string","description":"SPIFFE ID receiving the delegation, e.g. spiffe://domain-b.test/agent/booking-worker"},
				"scope":{"type":"array","items":{"type":"string"},"description":"capabilities to grant, e.g. [\"read:orders\",\"write:audit\"]"},
				"ttlSeconds":{"type":"integer","description":"lifetime in seconds (default 3600)"}
			},"required":["principal","delegate","scope"]}`),
			Handler: func(ctx context.Context, c *Client, args json.RawMessage) (string, bool) {
				var a struct {
					Principal  string   `json:"principal"`
					Delegate   string   `json:"delegate"`
					Scope      []string `json:"scope"`
					TTLSeconds int      `json:"ttlSeconds"`
				}
				if err := json.Unmarshal(args, &a); err != nil {
					return errText("issue", err)
				}
				if a.Principal == "" || a.Delegate == "" || len(a.Scope) == 0 {
					return errText("issue", fmt.Errorf("principal, delegate, and non-empty scope are required"))
				}
				raw, err := c.Issue(ctx, a)
				if err != nil {
					return errText("issue", err)
				}
				var r struct {
					Instance string `json:"instance"`
				}
				_ = json.Unmarshal(raw, &r)
				return fmt.Sprintf("Issued delegation %s → %s.\ninstance: %s (use with atlas_revoke)\n\n%s",
					a.Principal, a.Delegate, r.Instance, pretty(raw)), false
			},
		},
		{
			Name:        "atlas_verify",
			Description: "Verify a presented delegation record offline (no live authority call). Returns the decision (accept | reject | inconclusive), the causes, the six-check trace (identity binding, signature, freshness, scope, revocation, presenter binding), and the measured latency. Optionally pass requireScope to enforce an authorization gate (valid AND grants requireScope).",
			Schema: json.RawMessage(`{"type":"object","properties":{
				"record":{"type":"string","description":"the compact JWS delegation record to verify (from atlas_issue)"},
				"requireScope":{"type":"string","description":"optional action scope the capability must grant after passing verification"}
			},"required":["record"]}`),
			Handler: func(ctx context.Context, c *Client, args json.RawMessage) (string, bool) {
				var a struct {
					Record       string `json:"record"`
					RequireScope string `json:"requireScope"`
				}
				if err := json.Unmarshal(args, &a); err != nil {
					return errText("verify", err)
				}
				if strings.TrimSpace(a.Record) == "" {
					return errText("verify", fmt.Errorf("record is required"))
				}
				raw, err := c.Verify(ctx, a.Record)
				if err != nil {
					return errText("verify", err)
				}
				var r struct {
					Decision      string   `json:"decision"`
					Accept        bool     `json:"accept"`
					Causes        []string `json:"causes"`
					LatencyMicros int64    `json:"latencyMicros"`
				}
				_ = json.Unmarshal(raw, &r)
				head := fmt.Sprintf("Verdict: %s (%dµs)", r.Decision, r.LatencyMicros)
				if len(r.Causes) > 0 {
					head += " — " + fmt.Sprint(r.Causes)
				}
				if a.RequireScope != "" {
					if !r.Accept {
						return head + fmt.Sprintf("\nAuthorized: NO (capability not accepted for %q)\n\n%s", a.RequireScope, pretty(raw)), true
					}
					if !recordGrantsScope(a.Record, a.RequireScope) {
						return head + fmt.Sprintf("\nAuthorized: NO (valid, but does not grant %q)\n\n%s", a.RequireScope, pretty(raw)), true
					}
					head += fmt.Sprintf("\nAuthorized: YES (grants %q)", a.RequireScope)
				}
				return head + "\n\n" + pretty(raw), false
			},
		},
		{
			Name:        "atlas_revoke",
			Description: "Revoke a delegation by its instance id. The revocation is published as a signed snapshot; subsequent verifications of that record return reject (RevokedObservable) once the snapshot propagates, bounded by the freshness window R.",
			Schema: json.RawMessage(`{"type":"object","properties":{
				"instance":{"type":"string","description":"the instance id returned by atlas_issue"}
			},"required":["instance"]}`),
			Handler: func(ctx context.Context, c *Client, args json.RawMessage) (string, bool) {
				var a struct {
					Instance string `json:"instance"`
				}
				if err := json.Unmarshal(args, &a); err != nil {
					return errText("revoke", err)
				}
				if strings.TrimSpace(a.Instance) == "" {
					return errText("revoke", fmt.Errorf("instance is required"))
				}
				raw, err := c.Revoke(ctx, a.Instance)
				if err != nil {
					return errText("revoke", err)
				}
				return "Revoked " + a.Instance + ".\n\n" + pretty(raw), false
			},
		},
		{
			Name:        "atlas_delegations",
			Description: "List the delegations issued so far (metadata: principal, delegate, scope, expiry, revoked). Optionally filter by revoked ('true'|'false'), principal, or delegate.",
			Schema: json.RawMessage(`{"type":"object","properties":{
				"revoked":{"type":"string","description":"optional filter: 'true' or 'false'"},
				"principal":{"type":"string","description":"optional principal SPIFFE ID substring filter"},
				"delegate":{"type":"string","description":"optional delegate SPIFFE ID substring filter"}
			}}`),
			Handler: func(ctx context.Context, c *Client, args json.RawMessage) (string, bool) {
				var a struct {
					Revoked   string `json:"revoked"`
					Principal string `json:"principal"`
					Delegate  string `json:"delegate"`
				}
				if len(args) > 0 {
					_ = json.Unmarshal(args, &a)
				}
				raw, err := c.DelegationsFiltered(ctx, a.Revoked, a.Principal, a.Delegate)
				if err != nil {
					return errText("delegations", err)
				}
				return pretty(raw), false
			},
		},
		{
			Name:        "atlas_graph",
			Description: "Return the delegation graph (principal → delegate edges with scope and revocation state) for the current trust state.",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			Handler: func(ctx context.Context, c *Client, _ json.RawMessage) (string, bool) {
				raw, err := c.Graph(ctx)
				if err != nil {
					return errText("graph", err)
				}
				return pretty(raw), false
			},
		},
		{
			Name:        "atlas_audit",
			Description: "Return the recent audit log (issue / verify / revoke events), newest first. Use to inspect what has happened.",
			Schema: json.RawMessage(`{"type":"object","properties":{
				"limit":{"type":"integer","description":"max events to return (default 50)"}
			}}`),
			Handler: func(ctx context.Context, c *Client, args json.RawMessage) (string, bool) {
				var a struct {
					Limit int `json:"limit"`
				}
				_ = json.Unmarshal(args, &a)
				if a.Limit <= 0 {
					a.Limit = 50
				}
				raw, err := c.Audit(ctx, a.Limit)
				if err != nil {
					return errText("audit", err)
				}
				return pretty(raw), false
			},
		},
		{
			Name:        "atlas_inspect",
			Description: "Decode a compact JWS delegation record's header and claims locally without calling the server. Does NOT verify the signature — use atlas_verify to verify.",
			Schema: json.RawMessage(`{"type":"object","properties":{
				"record":{"type":"string","description":"compact JWS delegation record"}
			},"required":["record"]}`),
			Handler: func(_ context.Context, _ *Client, args json.RawMessage) (string, bool) {
				var a struct {
					Record string `json:"record"`
				}
				if err := json.Unmarshal(args, &a); err != nil {
					return errText("inspect", err)
				}
				hdr, claims, sigLen, err := decodeJWSUnverified(a.Record)
				if err != nil {
					return errText("inspect", err)
				}
				out, _ := json.MarshalIndent(map[string]any{
					"header":         json.RawMessage(hdr),
					"claims":         json.RawMessage(claims),
					"signatureBytes": sigLen,
					"verified":       false,
				}, "", "  ")
				return "Decoded (NOT verified — run atlas_verify before trusting):\n\n" + string(out), false
			},
		},
		{
			Name:        "atlas_stats",
			Description: "Return live server counters (issued, verified, accept/reject/inconclusive, revoked, snapshotAgeSecond) and trust domain metadata.",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			Handler: func(ctx context.Context, c *Client, _ json.RawMessage) (string, bool) {
				raw, err := c.Stats(ctx)
				if err != nil {
					return errText("stats", err)
				}
				return pretty(raw), false
			},
		},
		{
			Name:        "atlas_health",
			Description: "Check Atlas Server liveness (/health) and readiness (/readyz — whether a fresh signed revocation snapshot is held).",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			Handler: func(ctx context.Context, c *Client, _ json.RawMessage) (string, bool) {
				if err := c.Health(ctx); err != nil {
					return errText("health", err)
				}
				raw, err := c.Ready(ctx)
				if err != nil {
					return "Server healthy, readiness not satisfied:\n" + err.Error(), true
				}
				return pretty(raw), false
			},
		},
		{
			Name:        "atlas_bundle",
			Description: "Export the relying-party trust bundle (public keys + latest signed revocation snapshot) for offline verification.",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			Handler: func(ctx context.Context, c *Client, _ json.RawMessage) (string, bool) {
				raw, err := c.Bundle(ctx)
				if err != nil {
					return errText("bundle", err)
				}
				return pretty(raw), false
			},
		},
	}
}

func decodeJWSUnverified(rec string) (hdr, claims []byte, sigLen int, err error) {
	parts := strings.Split(strings.TrimSpace(rec), ".")
	if len(parts) != 3 {
		return nil, nil, 0, fmt.Errorf("not a compact JWS (expected 3 dot-separated segments)")
	}
	decodeObj := func(seg, label string) ([]byte, error) {
		raw, err := base64.RawURLEncoding.DecodeString(seg)
		if err != nil {
			return nil, fmt.Errorf("bad %s base64url: %w", label, err)
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return nil, fmt.Errorf("%s is not a JSON object", label)
		}
		return raw, nil
	}
	hdr, err = decodeObj(parts[0], "header")
	if err != nil {
		return nil, nil, 0, err
	}
	claims, err = decodeObj(parts[1], "payload")
	if err != nil {
		return nil, nil, 0, err
	}
	return hdr, claims, len(parts[2]), nil
}

func recordGrantsScope(rec, required string) bool {
	_, claimsRaw, _, err := decodeJWSUnverified(rec)
	if err != nil {
		return false
	}
	var claims struct {
		Scope []string `json:"scope"`
	}
	if json.Unmarshal(claimsRaw, &claims) != nil {
		return false
	}
	for _, s := range claims.Scope {
		if s == required {
			return true
		}
	}
	return false
}
