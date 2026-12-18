package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCORSOmittedWhenUnset(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test"}, clk)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	h := app.Router()

	for _, method := range []string{http.MethodOptions, http.MethodGet} {
		req := httptest.NewRequest(method, "/health", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("%s /health emitted Access-Control-Allow-Origin=%q when AllowOrigin is unset", method, got)
		}
	}

	appPinned, err := NewApp(Config{Domain: "domain-a.test", AllowOrigin: "https://console.example"}, clk)
	if err != nil {
		t.Fatalf("NewApp pinned: %v", err)
	}
	req := httptest.NewRequest(http.MethodOptions, "/verify", nil)
	rec := httptest.NewRecorder()
	appPinned.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://console.example" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want https://console.example", got)
	}
	if got := rec.Header().Get("Vary"); got != "Origin" {
		t.Fatalf("Vary = %q, want Origin", got)
	}

	appMulti, err := NewApp(Config{Domain: "domain-a.test", AllowOrigin: "https://a.example, https://b.example"}, clk)
	if err != nil {
		t.Fatalf("NewApp multi: %v", err)
	}
	for _, tc := range []struct {
		origin string
		want   string
	}{
		{origin: "https://a.example", want: "https://a.example"},
		{origin: "https://b.example", want: "https://b.example"},
		{origin: "https://evil.example", want: ""},
	} {
		r := httptest.NewRequest(http.MethodOptions, "/verify", nil)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		appMulti.Router().ServeHTTP(w, r)
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != tc.want {
			t.Fatalf("multi origin(%q) = %q, want %q", tc.origin, got, tc.want)
		}
		if got := w.Header().Get("Vary"); got != "Origin" {
			t.Fatalf("multi origin(%q) Vary = %q, want Origin", tc.origin, got)
		}
	}
}

func TestAPIKeyProtectsAllOperationalEndpoints(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test", APIKey: "s3cret"}, clk)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	h := app.Router()

	// Only /health is public when APIKey is configured.
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health without token = %d, want 200", rec.Code)
	}

	protected := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/readyz", ""},
		{http.MethodGet, "/version", ""},
		{http.MethodGet, "/delegations", ""},
		{http.MethodGet, "/audit", ""},
		{http.MethodGet, "/graph", ""},
		{http.MethodGet, "/stats", ""},
		{http.MethodGet, "/bundle", ""},
		{http.MethodGet, "/metrics", ""},
		{http.MethodGet, "/activity", ""},
		{http.MethodPost, "/issue", `{"principal":"spiffe://domain-a.test/p","delegate":"spiffe://domain-b.test/d","scope":["read:orders"]}`},
		{http.MethodPost, "/verify", `{"record":"bad"}`},
		{http.MethodPost, "/revoke", `{"instance":"bad"}`},
	}

	for _, ep := range protected {
		// Unauthenticated -> 401
		r1 := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
		w1 := httptest.NewRecorder()
		h.ServeHTTP(w1, r1)
		if w1.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token = %d, want 401", ep.method, ep.path, w1.Code)
		}

		// Authenticated -> allowed past auth middleware (not 401)
		r2 := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
		r2.Header.Set("Authorization", "Bearer s3cret")
		w2 := httptest.NewRecorder()
		h.ServeHTTP(w2, r2)
		if w2.Code == http.StatusUnauthorized {
			t.Errorf("%s %s with valid token returned 401", ep.method, ep.path)
		}
	}
}

func TestSessionAndMetricsSandboxGating(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}

	// Non-sandbox: /session must be disabled (404).
	prodApp, err := NewApp(Config{Domain: "domain-a.test"}, clk)
	if err != nil {
		t.Fatalf("NewApp non-sandbox: %v", err)
	}
	rec := httptest.NewRecorder()
	prodApp.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/session", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /session outside -sandbox = %d, want 404", rec.Code)
	}

	// Sandbox without API key: /session enabled + body-capped; /metrics disabled (403).
	sbApp, err := NewApp(Config{Domain: "domain-a.test", Sandbox: true}, clk)
	if err != nil {
		t.Fatalf("NewApp sandbox: %v", err)
	}
	sbRouter := sbApp.Router()

	recOK := httptest.NewRecorder()
	sbRouter.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, "/session", nil))
	if recOK.Code != http.StatusOK {
		t.Fatalf("POST /session in -sandbox = %d, want 200", recOK.Code)
	}
	var sessResp map[string]any
	if err := json.Unmarshal(recOK.Body.Bytes(), &sessResp); err != nil || sessResp["session"] == "" {
		t.Fatalf("POST /session invalid payload: %s (%v)", recOK.Body.String(), err)
	}

	// Oversized body on /session -> 413
	oversized := bytes.Repeat([]byte("a"), maxBodyBytes+64)
	recBig := httptest.NewRecorder()
	sbRouter.ServeHTTP(recBig, httptest.NewRequest(http.MethodPost, "/session", bytes.NewReader(oversized)))
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized POST /session = %d, want 413", recBig.Code)
	}

	// /metrics disabled in unauthenticated sandbox
	recMetrics := httptest.NewRecorder()
	sbRouter.ServeHTTP(recMetrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recMetrics.Code != http.StatusForbidden {
		t.Fatalf("GET /metrics in unauthenticated sandbox = %d, want 403", recMetrics.Code)
	}
}

func TestRateLimiterHardCapAndSweep(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	rl := newRateLimiter(60, clk)
	rl.maxBuckets = 3

	if !rl.allow("10.0.0.1") {
		t.Fatal("10.0.0.1 should be allowed")
	}
	clk.t = clk.t.Add(10 * time.Millisecond)
	if !rl.allow("10.0.0.2") {
		t.Fatal("10.0.0.2 should be allowed")
	}
	clk.t = clk.t.Add(10 * time.Millisecond)
	if !rl.allow("10.0.0.3") {
		t.Fatal("10.0.0.3 should be allowed")
	}
	// At cap -> 4th unseen IP evicts oldest (10.0.0.1) and succeeds instead of locking out new IPs.
	clk.t = clk.t.Add(10 * time.Millisecond)
	if !rl.allow("10.0.0.4") {
		t.Fatal("4th unseen IP should evict LRU bucket and be allowed")
	}
	rl.mu.Lock()
	_, hasOldest := rl.buckets["10.0.0.1"]
	n := len(rl.buckets)
	rl.mu.Unlock()
	if hasOldest || n != 3 {
		t.Fatalf("expected LRU bucket evicted and len=3, got hasOldest=%v len=%d", hasOldest, n)
	}
	// Advance past bucketTTL -> sweep clears idle buckets and allows new IP.
	clk.t = clk.t.Add(defaultBucketTTL + time.Second)
	if !rl.allow("10.0.0.5") {
		t.Fatal("unseen IP should be allowed after idle buckets expire and are swept")
	}
}

func TestRateLimitHTTP429(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test", RateLimitRPM: 6, Sandbox: true}, clk)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	// burst = 6/6 = 1 token; second request from same IP at same timestamp -> 429.
	h := app.Router()
	r1 := httptest.NewRequest(http.MethodPost, "/session", nil)
	r1.RemoteAddr = "192.0.2.10:1234"
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK {
		t.Fatalf("first /session = %d, want 200", w1.Code)
	}

	r2 := httptest.NewRequest(http.MethodPost, "/session", nil)
	r2.RemoteAddr = "192.0.2.10:1235"
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("second /session within burst = %d, want 429", w2.Code)
	}
}

func TestMaxTTLGuard(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}

	// Hard ceiling (> 30d) rejected at startup.
	if _, err := NewApp(Config{Domain: "domain-a.test", MaxTTL: 31 * 24 * time.Hour}, clk); err == nil {
		t.Fatal("NewApp should reject MaxTTL > 30d")
	}

	// Default MaxTTL (24h) refuses 48h delegation.
	app, err := NewApp(Config{Domain: "domain-a.test"}, clk)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if _, apiErr := app.Issue(app.def, "spiffe://domain-a.test/p", "spiffe://domain-b.test/d", []string{"read:orders"}, 48*time.Hour); apiErr == nil || apiErr.Status != 422 {
		t.Fatalf("48h TTL should be refused (422) under default 24h cap, got %+v", apiErr)
	}
	if _, apiErr := app.Issue(app.def, "spiffe://domain-a.test/p", "spiffe://domain-b.test/d", []string{"read:orders"}, 2*time.Hour); apiErr != nil {
		t.Fatalf("2h TTL should succeed under default 24h cap, got %+v", apiErr)
	}
}

func TestProductionModeFailClosed(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "authority.key")
	storePath := filepath.Join(dir, "state.json")

	cases := []struct {
		name string
		cfg  Config
	}{
		{"missing api key", Config{Domain: "domain-a.test", Prod: true, KeyPath: keyPath, StorePath: storePath}},
		{"missing key path", Config{Domain: "domain-a.test", Prod: true, APIKey: "secret", StorePath: storePath}},
		{"missing store path", Config{Domain: "domain-a.test", Prod: true, APIKey: "secret", KeyPath: keyPath}},
	}
	for _, tc := range cases {
		if _, err := NewApp(tc.cfg, clk); err == nil {
			t.Errorf("%s: expected fail-closed error in Prod mode", tc.name)
		}
	}

	if _, err := NewApp(Config{
		Domain:    "domain-a.test",
		Prod:      true,
		APIKey:    "secret",
		KeyPath:   keyPath,
		StorePath: storePath,
	}, clk); err != nil {
		t.Fatalf("valid Prod config failed: %v", err)
	}
}

func TestSandboxLocksDownBackupSessionAndUnknownRevoke(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test", Sandbox: true}, clk)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	h := app.Router()

	// Unauthenticated sandbox disables /backup -> 403.
	recBackup := httptest.NewRecorder()
	h.ServeHTTP(recBackup, httptest.NewRequest(http.MethodGet, "/backup", nil))
	if recBackup.Code != http.StatusForbidden {
		t.Fatalf("GET /backup in unauthenticated sandbox = %d, want 403", recBackup.Code)
	}

	// Missing X-Atlas-Session on /issue and /revoke -> 400 (no fallback to a.def).
	issueBody := `{"principal":"spiffe://domain-a.test/p","delegate":"spiffe://domain-b.test/d","scope":["read:orders"]}`
	recIss := httptest.NewRecorder()
	h.ServeHTTP(recIss, httptest.NewRequest(http.MethodPost, "/issue", strings.NewReader(issueBody)))
	if recIss.Code != http.StatusBadRequest {
		t.Fatalf("POST /issue without X-Atlas-Session in sandbox = %d, want 400", recIss.Code)
	}

	recRev := httptest.NewRecorder()
	h.ServeHTTP(recRev, httptest.NewRequest(http.MethodPost, "/revoke", strings.NewReader(`{"instance":"0123456789abcdef0123456789abcdef"}`)))
	if recRev.Code != http.StatusBadRequest {
		t.Fatalf("POST /revoke without X-Atlas-Session in sandbox = %d, want 400", recRev.Code)
	}

	// With valid X-Atlas-Session, revoking an unknown/never-issued instance -> 404.
	reqUnknown := httptest.NewRequest(http.MethodPost, "/revoke", strings.NewReader(`{"instance":"0123456789abcdef0123456789abcdef"}`))
	reqUnknown.Header.Set(sessionHeader, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	recUnknown := httptest.NewRecorder()
	h.ServeHTTP(recUnknown, reqUnknown)
	if recUnknown.Code != http.StatusNotFound {
		t.Fatalf("POST /revoke unknown instance in sandbox = %d, want 404 (%s)", recUnknown.Code, recUnknown.Body.String())
	}

	// Default store in sandbox has bounded limits too.
	if app.def.maxDelegations != sandboxMaxDelegations {
		t.Fatalf("sandbox a.def maxDelegations = %d, want %d", app.def.maxDelegations, sandboxMaxDelegations)
	}
}

func TestRequirePresenterEnforcement(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test", RequirePresenter: true}, clk)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	res, apiErr := app.Issue(app.def, "spiffe://domain-a.test/p", "spiffe://domain-b.test/agent/worker", []string{"read:orders"}, time.Hour)
	if apiErr != nil {
		t.Fatalf("Issue: %+v", apiErr)
	}

	// Over plain HTTP (no mTLS peer cert), presenter is absent -> must reject with PresenterAbsent.
	body, _ := json.Marshal(map[string]string{"record": res.Record})
	rec := httptest.NewRecorder()
	app.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/verify", bytes.NewReader(body)))
	if rec.Code != 200 {
		t.Fatalf("POST /verify status = %d", rec.Code)
	}
	var vr VerifyResult
	if err := json.Unmarshal(rec.Body.Bytes(), &vr); err != nil {
		t.Fatal(err)
	}
	if vr.Accept || vr.Decision != "reject" {
		t.Fatalf("expected reject when RequirePresenter=true and no presenter supplied, got %+v", vr)
	}
	if len(vr.Causes) == 0 || vr.Causes[0] != "PresenterAbsent" {
		t.Fatalf("expected PresenterAbsent cause, got %v", vr.Causes)
	}
}

func TestInvalidModeAndStoreGraphNilSafety(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	if _, err := NewApp(Config{Domain: "domain-a.test", Mode: "bogus"}, clk); err == nil {
		t.Fatal("expected NewApp to reject unknown Mode even without PermissionsFile")
	}

	s := NewStore(filepath.Join(t.TempDir(), "state.json"))
	s.order = append(s.order, "missing-instance")
	g := s.Graph()
	if len(g.Edges) != 0 {
		t.Fatalf("expected 0 graph edges for missing instance, got %d", len(g.Edges))
	}
	s.dirty = true
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush with nil order ref failed: %v", err)
	}
}
