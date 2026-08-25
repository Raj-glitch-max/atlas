package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadFileConfigValidAndErrors(t *testing.T) {
	if fc, err := loadFileConfig(""); err != nil || fc != nil {
		t.Fatalf("empty path should return nil, nil; got %v, %v", fc, err)
	}

	dir := t.TempDir()
	good := filepath.Join(dir, "atlas.json")
	if err := os.WriteFile(good, []byte(`{
		"addr": "127.0.0.1:9000",
		"trustDomain": "prod.example",
		"grant": ["read:orders", "write:audit"],
		"rateLimit": 120,
		"trustProxy": true,
		"logRequests": false
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fc, err := loadFileConfig(good)
	if err != nil {
		t.Fatalf("loadFileConfig valid: %v", err)
	}
	if fc.Addr != "127.0.0.1:9000" || fc.TrustDomain != "prod.example" || len(fc.Grant) != 2 {
		t.Fatalf("unexpected decoded config: %+v", fc)
	}
	if fc.RateLimit == nil || *fc.RateLimit != 120 || fc.TrustProxy == nil || !*fc.TrustProxy || fc.LogRequests == nil || *fc.LogRequests {
		t.Fatalf("unexpected pointer fields: %+v", fc)
	}

	// Unknown field rejected
	unknown := filepath.Join(dir, "unknown.json")
	_ = os.WriteFile(unknown, []byte(`{"unknownKey": 1}`), 0o600)
	if _, err := loadFileConfig(unknown); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("expected unknown field error, got %v", err)
	}

	// Trailing JSON rejected
	trailing := filepath.Join(dir, "trailing.json")
	_ = os.WriteFile(trailing, []byte(`{"addr":":8087"}{"addr":":9000"}`), 0o600)
	if _, err := loadFileConfig(trailing); err == nil {
		t.Fatal("expected trailing JSON error")
	}
}

func TestCustomRevocationWindowReflected(t *testing.T) {
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0).UTC()}
	app, err := NewApp(Config{Domain: "domain-a.test", RevocationWindow: 15 * time.Second}, clk)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Router())
	t.Cleanup(ts.Close)

	for _, ep := range []string{"/version", "/stats", "/readyz"} {
		code, body := getJSON(t, ts.URL+ep)
		if code != 200 || body["revocationR"] != "15s" {
			t.Fatalf("%s expected revocationR=15s (code %d), got %v", ep, code, body)
		}
	}

	// Advance clock by 16s -> /readyz must fail closed (503)
	clk.t = clk.t.Add(16 * time.Second)
	code, body := getJSON(t, ts.URL+"/readyz")
	if code != 503 || body["ready"] != false {
		t.Fatalf("stale snapshot expected 503 ready=false, got code=%d body=%v", code, body)
	}
}
