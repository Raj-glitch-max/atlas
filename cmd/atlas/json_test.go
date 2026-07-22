package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"
)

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
