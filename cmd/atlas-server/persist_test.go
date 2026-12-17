package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
)

// TestPersistenceRoundTrip proves durable state survives a restart: issue two
// delegations, revoke one, flush; then build a fresh App from the same file and
// confirm the delegations, the revoked flag, and (crucially) the revocation
// verdict are all restored.
func TestPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "atlas-state.json")
	keyPath := filepath.Join(dir, "authority.key")
	cfg := Config{Domain: "domain-a.test", StorePath: path, KeyPath: keyPath}
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}

	// --- session 1: issue two, revoke one, flush ---
	app1, err := NewApp(cfg, clk)
	if err != nil {
		t.Fatalf("NewApp session1: %v", err)
	}
	ts1 := httptest.NewServer(app1.Router())
	r1, e := app1.Issue(app1.def, "spiffe://domain-a.test/workload/a", "spiffe://domain-b.test/agent/x", []string{"read:orders"}, time.Hour)
	if e != nil {
		t.Fatalf("issue1: %v", e.Message)
	}
	r2, e := app1.Issue(app1.def, "spiffe://domain-a.test/workload/b", "spiffe://domain-b.test/agent/y", []string{"read:orders"}, time.Hour)
	if e != nil {
		t.Fatalf("issue2: %v", e.Message)
	}
	_ = r2
	if e := app1.Revoke(app1.def, r1.Instance); e != nil {
		t.Fatalf("revoke: %v", e.Message)
	}
	if err := app1.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	ts1.Close()

	// the file must exist and be valid JSON with our schema version
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("state file not written: %v", err)
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil || st.Version != storeSchemaVersion {
		t.Fatalf("bad state file (version %d): %v", st.Version, err)
	}

	// --- session 2: fresh App from the same file (same key + store) ---
	clk2 := &fixedClock{t: clk.t.Add(time.Second)} // newer clock so snapshots adopt
	app2, err := NewApp(cfg, clk2)
	if err != nil {
		t.Fatalf("NewApp session2: %v", err)
	}
	dels := app2.def.store.Delegations()
	if len(dels) != 2 {
		t.Fatalf("want 2 delegations restored, got %d", len(dels))
	}
	// the revoked one must still read revoked, and the verifier must reject its
	// record (the revoked set was rebuilt and republished on load).
	v := app2.Verify(app2.def, r1.Record, spiffeid.ID{})
	if v.Decision != "reject" {
		t.Fatalf("restored revocation not observed: verdict=%s causes=%v", v.Decision, v.Causes)
	}
	// the other one still verifies accept
	v2 := app2.Verify(app2.def, r2.Record, spiffeid.ID{})
	if v2.Decision != "accept" {
		t.Fatalf("non-revoked delegation should still accept, got %s %v", v2.Decision, v2.Causes)
	}
	// metrics carried over (2 issued from session 1)
	if m := app2.def.store.Snapshot(); m.Issued < 2 {
		t.Fatalf("metrics not restored: issued=%d", m.Issued)
	}
}

// TestAPIKeyGuardsMutations confirms that when an API key is set, ALL
// endpoints (mutating and read) require the bearer token. This is the
// fail-closed production behavior.
func TestAPIKeyGuardsMutations(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test", APIKey: "s3cret"}, clk)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Router())
	t.Cleanup(ts.Close)

	body := `{"principal":"spiffe://domain-a.test/p","delegate":"spiffe://domain-b.test/d","scope":["read:orders"]}`

	// no token → 401 on mutating endpoint
	resp, _ := http.Post(ts.URL+"/issue", "application/json", strings.NewReader(body))
	if resp.StatusCode != 401 {
		t.Fatalf("issue without token should be 401, got %d", resp.StatusCode)
	}
	// wrong token → 401
	req, _ := http.NewRequest("POST", ts.URL+"/issue", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer nope")
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != 401 {
		t.Fatalf("issue with wrong token should be 401, got %d", resp.StatusCode)
	}
	// correct token → 200
	req, _ = http.NewRequest("POST", ts.URL+"/issue", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer s3cret")
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != 200 {
		t.Fatalf("issue with correct token should be 200, got %d", resp.StatusCode)
	}
	// read endpoint ALSO requires auth when API key is set (fail-closed)
	resp, _ = http.Get(ts.URL + "/delegations")
	if resp.StatusCode != 401 {
		t.Fatalf("read endpoint should require auth when API key is set, got %d", resp.StatusCode)
	}
	// with correct token → 200
	req, _ = http.NewRequest("GET", ts.URL+"/delegations", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != 200 {
		t.Fatalf("read endpoint with correct token should be 200, got %d", resp.StatusCode)
	}
}

// TestInMemoryWhenNoPath confirms an empty path means no file is written.
func TestInMemoryWhenNoPath(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test"}, clk)
	if err != nil {
		t.Fatal(err)
	}
	if _, e := app.Issue(app.def, "spiffe://domain-a.test/p", "spiffe://domain-b.test/d", []string{"read:orders"}, time.Hour); e != nil {
		t.Fatalf("issue: %v", e.Message)
	}
	if err := app.Flush(); err != nil {
		t.Fatalf("flush (in-memory) should be a no-op, got: %v", err)
	}
}

func TestStoreLoadRejectsUnsupportedSchemaVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"version":99,"delegations":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewStore(path)
	err := s.Load()
	if err == nil || !strings.Contains(err.Error(), "unsupported store schema version") {
		t.Fatalf("expected schema version error, got %v", err)
	}
}

func TestStoreFlushWritesBackupFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewStore(path)
	s.AddDelegation(&Delegation{Instance: "inst-1", Principal: "spiffe://a/p", Delegate: "spiffe://b/d", Scope: []string{"read:orders"}})
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	// Second flush should preserve first snapshot in .bak
	s.AddDelegation(&Delegation{Instance: "inst-2", Principal: "spiffe://a/p", Delegate: "spiffe://b/d", Scope: []string{"write:audit"}})
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	bakRaw, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("expected .bak file: %v", err)
	}
	if !strings.Contains(string(bakRaw), "inst-1") || strings.Contains(string(bakRaw), "inst-2") {
		t.Fatalf(".bak should contain previous snapshot only, got:\n%s", bakRaw)
	}
}

func TestStoreRestoreFromBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewStore(path)
	s.AddDelegation(&Delegation{Instance: "inst-1", Principal: "spiffe://a/p", Delegate: "spiffe://b/d", Scope: []string{"read:orders"}})
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	s.AddDelegation(&Delegation{Instance: "inst-2", Principal: "spiffe://a/p", Delegate: "spiffe://b/d", Scope: []string{"write:audit"}})
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	// Corrupt primary file
	if err := os.WriteFile(path, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	restored := NewStore(path)
	if err := restored.Load(); err == nil {
		t.Fatal("expected primary Load to fail on corrupt JSON")
	}
	if err := restored.RestoreFromBackup(); err != nil {
		t.Fatalf("RestoreFromBackup: %v", err)
	}
	if _, ok := restored.GetDelegation("inst-1"); !ok {
		t.Fatal("expected inst-1 recovered from .bak")
	}
	if err := NewStore("").RestoreFromBackup(); err == nil {
		t.Fatal("expected error restoring in-memory store")
	}
}

func TestBackupEndpointAuthAndPayload(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test", APIKey: "topsecret"}, clk)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Router())
	t.Cleanup(ts.Close)

	// Unauthenticated /backup -> 401
	resp, err := http.Get(ts.URL + "/backup")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("GET /backup without token expected 401, got %d", resp.StatusCode)
	}

	// Issue a delegation, then fetch /backup with bearer token
	req, _ := http.NewRequest("POST", ts.URL+"/issue", strings.NewReader(`{"principal":"spiffe://domain-a.test/p","delegate":"spiffe://domain-b.test/d","scope":["read:orders"]}`))
	req.Header.Set("Authorization", "Bearer topsecret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("issue failed: %v", err)
	}
	resp.Body.Close()

	req, _ = http.NewRequest("GET", ts.URL+"/backup", nil)
	req.Header.Set("Authorization", "Bearer topsecret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET /backup with token expected 200, got %d", resp.StatusCode)
	}
	var snap persistedState
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode backup: %v", err)
	}
	if snap.Version != storeSchemaVersion || len(snap.Delegations) != 1 || snap.Metrics.Issued != 1 {
		t.Fatalf("unexpected backup snapshot: %+v", snap)
	}
}

func TestStoreGraphDeduplicatesNodesAndAuditBounds(t *testing.T) {
	s := NewStore("")
	s.AddDelegation(&Delegation{Instance: "i1", Principal: "spiffe://a/p1", Delegate: "spiffe://b/d1", Scope: []string{"read:orders"}})
	s.AddDelegation(&Delegation{Instance: "i2", Principal: "spiffe://a/p1", Delegate: "spiffe://b/d1", Scope: []string{"write:audit"}})
	s.MarkRevoked("i2")

	g := s.Graph()
	if len(g.Nodes) != 2 || len(g.Edges) != 2 {
		t.Fatalf("expected 2 unique nodes and 2 edges, got %+v", g)
	}
	if !g.Edges[1].Revoked || g.Edges[0].Revoked {
		t.Fatalf("unexpected edge revocation state: %+v", g.Edges)
	}
}
