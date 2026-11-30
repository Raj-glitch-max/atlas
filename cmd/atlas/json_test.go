package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func richMockServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"ready": true, "snapshotAgeSecond": 0.2, "revocationR": "2s"})
	})
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"version": "0.1.0-test", "trustDomain": "domain-a.test", "algorithm": "ES256 (P-256)", "revocationR": "2s"})
	})
	mux.HandleFunc("/delegations", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"delegations": []map[string]any{
				{"instance": "inst-1", "principal": "spiffe://domain-a.test/api", "delegate": "spiffe://domain-b.test/worker-1", "scope": []string{"read:orders"}, "revoked": false},
				{"instance": "inst-2", "principal": "spiffe://domain-a.test/billing", "delegate": "spiffe://domain-b.test/worker-2", "scope": []string{"write:audit"}, "revoked": true},
			},
		})
	})
	mux.HandleFunc("/graph", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"nodes": []map[string]string{{"id": "spiffe://domain-a.test/api"}, {"id": "spiffe://domain-b.test/worker-1"}},
			"edges": []map[string]any{
				{"from": "spiffe://domain-a.test/api", "to": "spiffe://domain-b.test/worker-1", "instance": "inst-1", "scope": []string{"read:orders"}, "revoked": false},
				{"from": "spiffe://domain-a.test/billing", "to": "spiffe://domain-b.test/worker-2", "instance": "inst-2", "scope": []string{"write:audit"}, "revoked": true},
			},
		})
	})
	mux.HandleFunc("/audit", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"events": []map[string]any{
				{"time": "2026-08-01T10:00:00Z", "type": "issue", "principal": "spiffe://domain-a.test/api", "delegate": "spiffe://domain-b.test/worker-1", "instance": "inst-1"},
				{"time": "2026-08-01T10:01:00Z", "type": "verify", "decision": "accept"},
				{"time": "2026-08-01T10:02:00Z", "type": "revoke", "instance": "inst-2"},
			},
		})
	})
	mux.HandleFunc("/stats", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"issued": 2, "revoked": 1, "verified": 4, "accept": 3, "reject": 1, "inconclusive": 0,
			"delegations": 2, "snapshotAgeSecond": 0.15, "trustDomain": "domain-a.test", "revocationR": "2s",
		})
	})
	mux.HandleFunc("/bundle", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"version": 1, "trustDomain": "domain-a.test",
			"keys":       map[string]string{"authority-key-1": "AAAA"},
			"revocation": map[string]any{"listId": "atlas-revlist:domain-a.test", "asOf": "2026-08-01T10:00:00Z", "revoked": []string{"inst-2"}, "sig": "AAAA"},
			"exportedAt": "2026-08-01T10:00:00Z",
		})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func sampleJWS(scopes ...string) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256","kid":"authority-key-1","typ":"atlas-record+jws"}`))
	plBytes, _ := json.Marshal(map[string]any{
		"sub":   "spiffe://domain-a.test/p",
		"act":   map[string]string{"sub": "spiffe://domain-b.test/d"},
		"scope": scopes,
	})
	pl := base64.RawURLEncoding.EncodeToString(plBytes)
	return hdr + "." + pl + ".c2ln"
}

func TestIssueJSONOutput(t *testing.T) {
	revoked := false
	ts := mockServer(t, &revoked)
	var out bytes.Buffer
	code := run([]string{
		"--api", ts.URL, "delegate", "--json",
		"--principal", "spiffe://domain-a.test/p",
		"--delegate", "spiffe://domain-b.test/d",
		"--scope", "read:orders",
	}, &out)
	if code != exitOK {
		t.Fatalf("delegate --json exit=%d out=%s", code, out.String())
	}
	var got issueResp
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode JSON output: %v\nraw:\n%s", err, out.String())
	}
	if got.Record != "REC.J.WS" || got.Instance != "inst-xyz" {
		t.Fatalf("unexpected grant payload: %+v", got)
	}
}

func TestVerifyOnlineJSONAndQuiet(t *testing.T) {
	revoked := false
	ts := mockServer(t, &revoked)
	rec := sampleJWS("read:orders")

	var out bytes.Buffer
	code := run([]string{"--api", ts.URL, "verify", "--json", "--require-scope", "read:orders", rec}, &out)
	if code != exitOK {
		t.Fatalf("verify --json accept exit=%d out=%s", code, out.String())
	}
	var res struct {
		Decision      string `json:"decision"`
		Accept        bool   `json:"accept"`
		Mode          string `json:"mode"`
		RequiredScope string `json:"requiredScope"`
		Authorized    *bool  `json:"authorized"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode verify json: %v\n%s", err, out.String())
	}
	if res.Decision != "accept" || !res.Accept || res.Mode != "online" || res.Authorized == nil || !*res.Authorized {
		t.Fatalf("unexpected verify json: %+v", res)
	}

	// Missing required scope → exitNonPass, authorized=false
	out.Reset()
	code = run([]string{"--api", ts.URL, "verify", "--json", "--require-scope", "write:orders", rec}, &out)
	if code != exitNonPass {
		t.Fatalf("missing scope should exit %d, got %d", exitNonPass, code)
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode verify json: %v", err)
	}
	if res.Authorized == nil || *res.Authorized {
		t.Fatalf("expected authorized=false, got %+v", res)
	}

	// Quiet mode suppresses stdout while keeping exit code
	out.Reset()
	if code = run([]string{"--api", ts.URL, "verify", "-q", rec}, &out); code != exitOK || out.Len() != 0 {
		t.Fatalf("quiet accept expected exit 0 empty out, got %d %q", code, out.String())
	}
	revoked = true
	if code = run([]string{"--api", ts.URL, "verify", "-q", rec}, &out); code != exitNonPass || out.Len() != 0 {
		t.Fatalf("quiet reject expected exit %d empty out, got %d %q", exitNonPass, code, out.String())
	}
}

func TestInspectJSONOutput(t *testing.T) {
	rec := sampleJWS("read:orders", "write:audit")
	var out bytes.Buffer
	if code := run([]string{"inspect", "--json", rec}, &out); code != exitOK {
		t.Fatalf("inspect --json exit=%d out=%s", code, out.String())
	}
	var got struct {
		Header         map[string]any `json:"header"`
		Claims         map[string]any `json:"claims"`
		SignatureBytes int            `json:"signatureBytes"`
		Verified       bool           `json:"verified"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode inspect json: %v\n%s", err, out.String())
	}
	if got.Header["alg"] != "ES256" || got.Claims["sub"] != "spiffe://domain-a.test/p" || got.SignatureBytes != 4 || got.Verified {
		t.Fatalf("unexpected inspect json: %+v", got)
	}
}

func TestRevokeJSONAndUsage(t *testing.T) {
	revoked := false
	ts := mockServer(t, &revoked)
	var out bytes.Buffer
	if code := run([]string{"--api", ts.URL, "revoke"}, &out); code != exitUsage {
		t.Fatalf("revoke without instance should exit %d, got %d", exitUsage, code)
	}
	out.Reset()
	if code := run([]string{"--api", ts.URL, "revoke", "--json", "inst-xyz"}, &out); code != exitOK {
		t.Fatalf("revoke --json exit=%d out=%s", code, out.String())
	}
	var got struct {
		Revoked  bool   `json:"revoked"`
		Instance string `json:"instance"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode revoke json: %v", err)
	}
	if !got.Revoked || got.Instance != "inst-xyz" {
		t.Fatalf("unexpected revoke json: %+v", got)
	}
}

func TestDelegationsJSONAndFilters(t *testing.T) {
	ts := richMockServer(t)
	var out bytes.Buffer

	// Mutually exclusive flags → usage exit
	if code := run([]string{"--api", ts.URL, "delegations", "--active", "--revoked"}, &out); code != exitUsage {
		t.Fatalf("--active --revoked should exit %d, got %d", exitUsage, code)
	}

	out.Reset()
	if code := run([]string{"--api", ts.URL, "delegations", "--json", "--active", "--principal", "api"}, &out); code != exitOK {
		t.Fatalf("delegations --json exit=%d out=%s", code, out.String())
	}
	var got struct {
		Delegations []delegation `json:"delegations"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode delegations json: %v", err)
	}
	if len(got.Delegations) != 1 || got.Delegations[0].Instance != "inst-1" {
		t.Fatalf("expected only inst-1, got %+v", got.Delegations)
	}

	out.Reset()
	if code := run([]string{"--api", ts.URL, "delegations", "--json", "--revoked", "--delegate", "worker-2"}, &out); code != exitOK {
		t.Fatalf("delegations --revoked --json exit=%d", code)
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode revoked delegations json: %v", err)
	}
	if len(got.Delegations) != 1 || got.Delegations[0].Instance != "inst-2" {
		t.Fatalf("expected only inst-2, got %+v", got.Delegations)
	}
}

func TestGraphJSONAndDOT(t *testing.T) {
	ts := richMockServer(t)
	var out bytes.Buffer

	if code := run([]string{"--api", ts.URL, "graph", "--json", "--dot"}, &out); code != exitUsage {
		t.Fatalf("--json --dot should exit %d, got %d", exitUsage, code)
	}

	out.Reset()
	if code := run([]string{"--api", ts.URL, "graph", "--json"}, &out); code != exitOK {
		t.Fatalf("graph --json exit=%d out=%s", code, out.String())
	}
	var g graphResp
	if err := json.Unmarshal(out.Bytes(), &g); err != nil {
		t.Fatalf("decode graph json: %v", err)
	}
	if len(g.Edges) != 2 || len(g.Nodes) != 2 {
		t.Fatalf("unexpected graph json: %+v", g)
	}

	out.Reset()
	if code := run([]string{"--api", ts.URL, "graph", "--dot"}, &out); code != exitOK {
		t.Fatalf("graph --dot exit=%d out=%s", code, out.String())
	}
	dot := out.String()
	if !strings.Contains(dot, "digraph atlas_delegations") || !strings.Contains(dot, "style=dashed") || !strings.Contains(dot, "read:orders") {
		t.Fatalf("unexpected DOT output:\n%s", dot)
	}
}

func TestAuditJSONAndTypeFilter(t *testing.T) {
	ts := richMockServer(t)
	var out bytes.Buffer
	if code := run([]string{"--api", ts.URL, "audit", "--json", "--type", "revoke"}, &out); code != exitOK {
		t.Fatalf("audit --json exit=%d out=%s", code, out.String())
	}
	var got auditResp
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode audit json: %v", err)
	}
	if len(got.Events) != 1 || got.Events[0].Type != "revoke" || got.Events[0].Instance != "inst-2" {
		t.Fatalf("expected 1 revoke event, got %+v", got.Events)
	}
}

func TestDoctorJSONAndBundleValidation(t *testing.T) {
	ts := richMockServer(t)
	var out bytes.Buffer
	if code := run([]string{"--api", ts.URL, "doctor", "--json"}, &out); code != exitOK {
		t.Fatalf("doctor --json exit=%d out=%s", code, out.String())
	}
	var online map[string]any
	if err := json.Unmarshal(out.Bytes(), &online); err != nil {
		t.Fatalf("decode doctor json: %v", err)
	}
	if online["ok"] != true || online["reachable"] != true {
		t.Fatalf("unexpected doctor online json: %v", online)
	}

	// Valid fresh bundle
	path, _ := buildBundle(t, false, time.Now().Truncate(time.Millisecond))
	out.Reset()
	if code := run([]string{"doctor", "--json", "--bundle", path, "--max-staleness", "5m"}, &out); code != exitOK {
		t.Fatalf("doctor --bundle valid exit=%d out=%s", code, out.String())
	}
	var bRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &bRes); err != nil {
		t.Fatalf("decode doctor bundle json: %v", err)
	}
	bMap := bRes["bundle"].(map[string]any)
	if bRes["ok"] != true || bMap["valid"] != true || bMap["fresh"] != true {
		t.Fatalf("expected valid fresh bundle, got %v", bRes)
	}

	// Stale bundle exits non-zero
	stalePath, _ := buildBundle(t, false, time.Now().Add(-30*time.Second).Truncate(time.Millisecond))
	out.Reset()
	if code := run([]string{"doctor", "--json", "--bundle", stalePath, "--max-staleness", "1s"}, &out); code != exitError {
		t.Fatalf("doctor --bundle stale expected exit %d, got %d", exitError, code)
	}
}

func TestVersionAndBundleJSON(t *testing.T) {
	ts := richMockServer(t)
	var out bytes.Buffer
	if code := run([]string{"--api", ts.URL, "version", "--json"}, &out); code != exitOK {
		t.Fatalf("version --json exit=%d out=%s", code, out.String())
	}
	var vRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &vRes); err != nil {
		t.Fatalf("decode version json: %v", err)
	}
	if vRes["clientVersion"] == "" || vRes["server"] == nil {
		t.Fatalf("unexpected version json: %v", vRes)
	}

	outPath := filepath.Join(t.TempDir(), "bundle.json")
	out.Reset()
	if code := run([]string{"--api", ts.URL, "bundle", "--json", "-o", outPath}, &out); code != exitOK {
		t.Fatalf("bundle --json exit=%d out=%s", code, out.String())
	}
	var bRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &bRes); err != nil {
		t.Fatalf("decode bundle json: %v", err)
	}
	if bRes["trustDomain"] != "domain-a.test" || bRes["revoked"] != float64(1) {
		t.Fatalf("unexpected bundle json: %v", bRes)
	}
}

func TestStatsTableAndJSON(t *testing.T) {
	ts := richMockServer(t)
	var out bytes.Buffer
	if code := run([]string{"--api", ts.URL, "stats"}, &out); code != exitOK {
		t.Fatalf("stats exit=%d out=%s", code, out.String())
	}
	if !strings.Contains(out.String(), "domain-a.test") || !strings.Contains(out.String(), "accept=3") {
		t.Fatalf("unexpected stats table:\n%s", out.String())
	}

	out.Reset()
	if code := run([]string{"--api", ts.URL, "stats", "--json"}, &out); code != exitOK {
		t.Fatalf("stats --json exit=%d out=%s", code, out.String())
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode stats json: %v", err)
	}
	if got["issued"] != float64(2) || got["revoked"] != float64(1) {
		t.Fatalf("unexpected stats json: %v", got)
	}
}

func TestSessionHeaderPropagation(t *testing.T) {
	var seenSession, seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenSession = r.Header.Get("X-Atlas-Session")
		seenAuth = r.Header.Get("Authorization")
		json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	}))
	defer srv.Close()

	var out bytes.Buffer
	code := run([]string{"--api", srv.URL, "--api-key", "k1", "--session", "0123456789abcdef0123456789abcdef", "doctor"}, &out)
	if code != exitOK {
		t.Fatalf("doctor exit=%d out=%s", code, out.String())
	}
	if seenSession != "0123456789abcdef0123456789abcdef" || seenAuth != "Bearer k1" {
		t.Fatalf("headers not forwarded: session=%q auth=%q", seenSession, seenAuth)
	}
}
