package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func getJSON(t *testing.T, url string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestDelegationsQueryFiltering(t *testing.T) {
	_, ts, _ := newTestServer(t)
	_, i1 := post(t, ts.URL+"/issue", issueReq{
		Principal: "spiffe://domain-a.test/workload/orders",
		Delegate:  "spiffe://domain-b.test/agent/alpha",
		Scope:     []string{"read:orders"}, TTLSeconds: 300,
	})
	_, i2 := post(t, ts.URL+"/issue", issueReq{
		Principal: "spiffe://domain-a.test/workload/billing",
		Delegate:  "spiffe://domain-b.test/agent/beta",
		Scope:     []string{"write:audit"}, TTLSeconds: 300,
	})
	post(t, ts.URL+"/revoke", revokeReq{Instance: i2["instance"].(string)})

	// ?revoked=false -> only i1
	code, body := getJSON(t, ts.URL+"/delegations?revoked=false")
	if code != 200 {
		t.Fatalf("status=%d", code)
	}
	list := body["delegations"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["instance"] != i1["instance"] {
		t.Fatalf("expected only active i1, got %v", list)
	}

	// ?revoked=true&delegate=beta -> only i2
	code, body = getJSON(t, ts.URL+"/delegations?revoked=true&delegate=beta")
	if code != 200 {
		t.Fatalf("status=%d", code)
	}
	list = body["delegations"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["instance"] != i2["instance"] {
		t.Fatalf("expected only revoked i2, got %v", list)
	}

	// ?principal=orders -> only i1
	code, body = getJSON(t, ts.URL+"/delegations?principal=orders")
	if code != 200 || len(body["delegations"].([]any)) != 1 {
		t.Fatalf("principal filter failed: code=%d body=%v", code, body)
	}

	// invalid ?revoked=maybe -> 400
	if code, _ = getJSON(t, ts.URL+"/delegations?revoked=maybe"); code != 400 {
		t.Fatalf("invalid revoked filter expected 400, got %d", code)
	}
	_ = time.Second
}

func TestGetDelegationByID(t *testing.T) {
	_, ts, _ := newTestServer(t)
	_, issued := post(t, ts.URL+"/issue", issueReq{
		Principal: "spiffe://domain-a.test/workload/orders",
		Delegate:  "spiffe://domain-b.test/agent/alpha",
		Scope:     []string{"read:orders"}, TTLSeconds: 300,
	})
	inst := issued["instance"].(string)

	code, got := getJSON(t, ts.URL+"/delegations/"+inst)
	if code != 200 || got["instance"] != inst || got["revoked"] != false {
		t.Fatalf("GET /delegations/%s failed: code=%d body=%v", inst, code, got)
	}
	if code, _ := getJSON(t, ts.URL+"/delegations/nonexistent-inst"); code != 404 {
		t.Fatalf("missing instance expected 404, got %d", code)
	}
	if code, _ := getJSON(t, ts.URL+"/delegations/a/b"); code != 404 {
		t.Fatalf("nested path expected 404, got %d", code)
	}
}

func TestAuditFilterAndLimitBounds(t *testing.T) {
	_, ts, _ := newTestServer(t)
	_, issued := post(t, ts.URL+"/issue", issueReq{
		Principal: "spiffe://domain-a.test/workload/orders",
		Delegate:  "spiffe://domain-b.test/agent/alpha",
		Scope:     []string{"read:orders"}, TTLSeconds: 300,
	})
	post(t, ts.URL+"/verify", verifyReq{Record: issued["record"].(string)})
	post(t, ts.URL+"/revoke", revokeReq{Instance: issued["instance"].(string)})

	code, body := getJSON(t, ts.URL+"/audit?type=revoke")
	if code != 200 {
		t.Fatalf("status=%d", code)
	}
	evs := body["events"].([]any)
	if len(evs) != 1 || evs[0].(map[string]any)["type"] != "revoke" {
		t.Fatalf("expected 1 revoke event, got %v", evs)
	}

	if code, _ := getJSON(t, ts.URL+"/audit?limit=0"); code != 400 {
		t.Fatalf("limit=0 expected 400, got %d", code)
	}
	if code, _ := getJSON(t, ts.URL+"/audit?limit=abc"); code != 400 {
		t.Fatalf("non-numeric limit expected 400, got %d", code)
	}
	if code, _ := getJSON(t, ts.URL+"/audit?limit=50000"); code != 200 {
		t.Fatalf("large limit should clamp to 200 OK, got %d", code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	_, ts, _ := newTestServer(t)
	resp, err := http.Get(ts.URL + "/bundle")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header: %v", resp.Header)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing no-store on /bundle: %v", resp.Header)
	}
}

func TestTrailingJSONAndMethodNotAllowed(t *testing.T) {
	_, ts, _ := newTestServer(t)
	resp, err := http.Post(ts.URL+"/verify", "application/json", strings.NewReader(`{"record":"abc"}{"extra":1}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("trailing JSON token expected 400, got %d", resp.StatusCode)
	}

	resp, err = http.Get(ts.URL + "/issue")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Fatalf("GET /issue expected 405, got %d", resp.StatusCode)
	}
}

func TestOperationalPrometheusMetrics(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test", APIKey: "secret", RateLimitRPM: 6}, clk)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Router())
	t.Cleanup(ts.Close)

	// Trigger auth denied (401)
	resp, _ := http.Post(ts.URL+"/issue", "application/json", strings.NewReader(`{}`))
	resp.Body.Close()
	// Trigger rate limit (429) after burst=1 (authenticated requests still hit rate limiter)
	for i := 0; i < 2; i++ {
		req, _ := http.NewRequest("POST", ts.URL+"/verify", strings.NewReader(`{"record":"a"}`))
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Content-Type", "application/json")
		r, _ := http.DefaultClient.Do(req)
		r.Body.Close()
	}

	// Create one active session
	req, _ := http.NewRequest("GET", ts.URL+"/delegations", nil)
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set(sessionHeader, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	r2, _ := http.DefaultClient.Do(req)
	r2.Body.Close()

	mReq, _ := http.NewRequest("GET", ts.URL+"/metrics", nil)
	mReq.Header.Set("Authorization", "Bearer secret")
	mResp, err := http.DefaultClient.Do(mReq)
	if err != nil {
		t.Fatal(err)
	}
	defer mResp.Body.Close()
	raw, _ := io.ReadAll(mResp.Body)
	body := string(raw)
	for _, want := range []string{
		"atlas_sessions_active 1",
		"atlas_rate_limited_total 2",
		"atlas_auth_denied_total 1",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
}

func TestCORSPinnedOriginSetsVaryHeader(t *testing.T) {
	app, err := NewApp(Config{Domain: "domain-a.test", AllowOrigin: "https://atlas.example"}, systemClock{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Router())
	t.Cleanup(ts.Close)

	req, _ := http.NewRequest(http.MethodOptions, ts.URL+"/verify", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "https://atlas.example" {
		t.Fatalf("expected pinned origin, got %q", resp.Header.Get("Access-Control-Allow-Origin"))
	}
	if !strings.Contains(resp.Header.Get("Vary"), "Origin") {
		t.Fatalf("expected Vary: Origin for pinned CORS, got %q", resp.Header.Get("Vary"))
	}
}

func TestRepeatedRevokeIdempotentMetrics(t *testing.T) {
	_, ts, _ := newTestServer(t)
	_, issued := post(t, ts.URL+"/issue", issueReq{
		Principal: "spiffe://domain-a.test/workload/orders",
		Delegate:  "spiffe://domain-b.test/agent/alpha",
		Scope:     []string{"read:orders"}, TTLSeconds: 300,
	})
	inst := issued["instance"].(string)

	for i := 0; i < 3; i++ {
		resp, _ := post(t, ts.URL+"/revoke", revokeReq{Instance: inst})
		if resp.StatusCode != 200 {
			t.Fatalf("revoke #%d status=%d", i+1, resp.StatusCode)
		}
	}
	_, stats := getJSON(t, ts.URL+"/stats")
	if stats["revoked"] != float64(1) {
		t.Fatalf("expected revoked=1 after repeated revoke, got %v", stats["revoked"])
	}
}

func TestIssueValidationErrors(t *testing.T) {
	_, ts, _ := newTestServer(t)
	cases := []struct {
		name string
		body string
	}{
		{"missing principal", `{"delegate":"spiffe://domain-b.test/d","scope":["read:orders"]}`},
		{"empty scope", `{"principal":"spiffe://domain-a.test/p","delegate":"spiffe://domain-b.test/d","scope":[]}`},
		{"bad principal spiffe", `{"principal":"not-spiffe","delegate":"spiffe://domain-b.test/d","scope":["read:orders"]}`},
		{"bad delegate spiffe", `{"principal":"spiffe://domain-a.test/p","delegate":"not-spiffe","scope":["read:orders"]}`},
		{"unknown field", `{"principal":"spiffe://domain-a.test/p","delegate":"spiffe://domain-b.test/d","scope":["read:orders"],"extra":1}`},
	}
	for _, tc := range cases {
		resp, err := http.Post(ts.URL+"/issue", "application/json", strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("%s: expected 400, got %d", tc.name, resp.StatusCode)
		}
	}
}
