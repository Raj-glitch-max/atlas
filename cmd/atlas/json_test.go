package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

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
