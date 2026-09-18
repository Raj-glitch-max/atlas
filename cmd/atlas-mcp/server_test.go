package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// mockAtlas stands in for cmd/atlas-server so the MCP layer can be tested in
// isolation.
func mockAtlas(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	})
	mux.HandleFunc("/issue", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"record": "eyJ...jws", "instance": "abc123", "scope": []string{"read:orders"}})
	})
	mux.HandleFunc("/verify", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"decision": "accept", "accept": true, "causes": []string{}, "latencyMicros": 207, "trace": []any{}})
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"revoked": true, "instance": "abc123"})
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"ready": true, "revocationR": "2s"})
	})
	mux.HandleFunc("/stats", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issued": 3, "revoked": 1, "trustDomain": "domain-a.test"})
	})
	mux.HandleFunc("/bundle", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"version": 1, "trustDomain": "domain-a.test"})
	})
	mux.HandleFunc("/delegations", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"query": r.URL.RawQuery, "delegations": []any{}})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

// run feeds newline-delimited JSON-RPC requests through the server and returns
// the decoded responses.
func run(t *testing.T, srv *Server, reqs ...string) []rpcResponse {
	t.Helper()
	in := strings.NewReader(strings.Join(reqs, "\n") + "\n")
	var out bytes.Buffer
	if err := srv.Serve(in, &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	var resps []rpcResponse
	dec := json.NewDecoder(&out)
	for dec.More() {
		var r rpcResponse
		if err := dec.Decode(&r); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		resps = append(resps, r)
	}
	return resps
}

func TestInitializeAndToolsList(t *testing.T) {
	ts := mockAtlas(t)
	srv := NewServer(NewClient(ts.URL, ""))
	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	// notification produces no response → expect exactly 2 responses.
	if len(resps) != 2 {
		t.Fatalf("want 2 responses, got %d", len(resps))
	}
	init, _ := json.Marshal(resps[0].Result)
	if !strings.Contains(string(init), "atlas-mcp") || !strings.Contains(string(init), "2024-11-05") {
		t.Fatalf("bad initialize result: %s", init)
	}
	list, _ := json.Marshal(resps[1].Result)
	for _, want := range []string{"atlas_issue", "atlas_verify", "atlas_revoke", "atlas_graph", "atlas_audit", "atlas_delegations"} {
		if !strings.Contains(string(list), want) {
			t.Fatalf("tools/list missing %q: %s", want, list)
		}
	}
}

func TestToolCallIssueAndVerify(t *testing.T) {
	ts := mockAtlas(t)
	srv := NewServer(NewClient(ts.URL, ""))

	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atlas_issue","arguments":{"principal":"spiffe://domain-a.test/p","delegate":"spiffe://domain-b.test/d","scope":["read:orders"]}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atlas_verify","arguments":{"record":"eyJ...jws"}}}`,
	)
	if len(resps) != 2 {
		t.Fatalf("want 2 responses, got %d", len(resps))
	}
	if text := resultText(t, resps[0]); !strings.Contains(text, "abc123") {
		t.Fatalf("issue result missing instance: %s", text)
	}
	if text := resultText(t, resps[1]); !strings.Contains(text, "accept") || !strings.Contains(text, "207") {
		t.Fatalf("verify result wrong: %s", text)
	}
}

func TestUnknownToolIsError(t *testing.T) {
	ts := mockAtlas(t)
	srv := NewServer(NewClient(ts.URL, ""))
	resps := run(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atlas_nope","arguments":{}}}`)
	if len(resps) != 1 || resps[0].Error == nil {
		t.Fatalf("unknown tool should return a JSON-RPC error, got %+v", resps)
	}
}

func TestUnreachableServerToolReportsError(t *testing.T) {
	srv := NewServer(NewClient("http://127.0.0.1:1", "")) // nothing listening
	resps := run(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atlas_delegations","arguments":{}}}`)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}
	text := resultText(t, resps[0])
	if !strings.Contains(text, "failed") {
		t.Fatalf("expected an error result, got: %s", text)
	}
	// isError must be true so the agent knows the call failed.
	m, _ := json.Marshal(resps[0].Result)
	if !strings.Contains(string(m), "\"isError\":true") {
		t.Fatalf("expected isError:true, got %s", m)
	}
}

func TestMethodNotFound(t *testing.T) {
	ts := mockAtlas(t)
	srv := NewServer(NewClient(ts.URL, ""))
	resps := run(t, srv, `{"jsonrpc":"2.0","id":9,"method":"bogus/method"}`)
	if len(resps) != 1 || resps[0].Error == nil || resps[0].Error.Code != -32601 {
		t.Fatalf("want method-not-found error, got %+v", resps)
	}
}

func resultText(t *testing.T, r rpcResponse) string {
	t.Helper()
	m, _ := json.Marshal(r.Result)
	var res struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	_ = json.Unmarshal(m, &res)
	if len(res.Content) == 0 {
		t.Fatalf("no content in result: %s", m)
	}
	return res.Content[0].Text
}

// DEFECT D7: The agent-facing MCP server exposes atlas_issue and atlas_revoke by default;
// no MCP enforcement point exists.
// This test asserts the CURRENT WRONG behavior: issue and revoke tools are available without any enforcement.
// After fix, this test should be renamed TestD7_MCPEnforcementExists and inverted.
func TestDefectD7_MCPNoEnforcement(t *testing.T) {
	ts := mockAtlas(t)
	srv := NewServer(NewClient(ts.URL, ""))

	// List tools - should include atlas_issue and atlas_revoke by default
	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)

	listText := ""
	for _, r := range resps {
		if r.Result != nil {
			m, _ := json.Marshal(r.Result)
			if strings.Contains(string(m), "atlas_issue") {
				listText = string(m)
				break
			}
		}
	}

	// CURRENT WRONG BEHAVIOR: atlas_issue and atlas_revoke are in the tools list by default
	if !strings.Contains(listText, "atlas_issue") || !strings.Contains(listText, "atlas_revoke") {
		t.Fatalf("DEFECT D7 NOT REPRODUCED: tools list missing atlas_issue or atlas_revoke: %s", listText)
	}

	// Call atlas_issue directly - should succeed (no enforcement)
	resps = run(t, srv,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atlas_issue","arguments":{"principal":"spiffe://domain-a.test/p","delegate":"spiffe://domain-b.test/d","scope":["read:orders"]}}}`,
	)
	if len(resps) != 1 || resps[0].Error != nil {
		t.Fatalf("DEFECT D7 NOT REPRODUCED: atlas_issue failed: %+v", resps)
	}
	if !strings.Contains(resultText(t, resps[0]), "abc123") {
		t.Fatalf("DEFECT D7 NOT REPRODUCED: atlas_issue result unexpected: %s", resultText(t, resps[0]))
	}

	// Call atlas_revoke directly - should succeed (no enforcement)
	resps = run(t, srv,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"atlas_revoke","arguments":{"instance":"abc123"}}}`,
	)
	if len(resps) != 1 || resps[0].Error != nil {
		t.Fatalf("DEFECT D7 NOT REPRODUCED: atlas_revoke failed: %+v", resps)
	}
	if !strings.Contains(resultText(t, resps[0]), "revoked") {
		t.Fatalf("DEFECT D7 NOT REPRODUCED: atlas_revoke result unexpected: %s", resultText(t, resps[0]))
	}

	t.Logf("DEFECT D7 REPRODUCED: atlas_issue and atlas_revoke available by default with no enforcement")
}

func TestToolInspectValidAndMalformed(t *testing.T) {
	ts := mockAtlas(t)
	srv := NewServer(NewClient(ts.URL, ""))
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256","kid":"k1","typ":"atlas-record+jws"}`))
	pl := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"spiffe://domain-a.test/p","scope":["read:orders"]}`))
	rec := hdr + "." + pl + ".c2lu"

	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atlas_inspect","arguments":{"record":"`+rec+`"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atlas_inspect","arguments":{"record":"bad-jws"}}}`,
	)
	if len(resps) != 2 {
		t.Fatalf("want 2 responses, got %d", len(resps))
	}
	if txt := resultText(t, resps[0]); !strings.Contains(txt, "NOT verified") || !strings.Contains(txt, "read:orders") {
		t.Fatalf("unexpected inspect output: %s", txt)
	}
	rawErr, _ := json.Marshal(resps[1].Result)
	if !strings.Contains(string(rawErr), `"isError":true`) {
		t.Fatalf("malformed record should return isError:true, got %s", rawErr)
	}
}

func TestToolVerifyRequireScope(t *testing.T) {
	ts := mockAtlas(t)
	srv := NewServer(NewClient(ts.URL, ""))
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256","kid":"k1","typ":"atlas-record+jws"}`))
	pl := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"spiffe://domain-a.test/p","scope":["read:orders"]}`))
	rec := hdr + "." + pl + ".c2ln"

	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atlas_verify","arguments":{"record":"`+rec+`","requireScope":"read:orders"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atlas_verify","arguments":{"record":"`+rec+`","requireScope":"delete:all"}}}`,
	)
	if len(resps) != 2 {
		t.Fatalf("want 2 responses, got %d", len(resps))
	}
	if txt := resultText(t, resps[0]); !strings.Contains(txt, "Authorized: YES") {
		t.Fatalf("expected Authorized: YES, got %s", txt)
	}
	rawDenied, _ := json.Marshal(resps[1].Result)
	if !strings.Contains(string(rawDenied), `"isError":true`) || !strings.Contains(string(rawDenied), "Authorized: NO") {
		t.Fatalf("expected Authorized: NO + isError:true, got %s", rawDenied)
	}
}

func TestToolsStatsHealthAndBundle(t *testing.T) {
	ts := mockAtlas(t)
	srv := NewServer(NewClient(ts.URL, ""))
	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atlas_stats","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atlas_health","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atlas_bundle","arguments":{}}}`,
	)
	if len(resps) != 3 {
		t.Fatalf("want 3 responses, got %d", len(resps))
	}
	if !strings.Contains(resultText(t, resps[0]), `"issued": 3`) {
		t.Fatalf("unexpected stats output: %s", resultText(t, resps[0]))
	}
	if !strings.Contains(resultText(t, resps[1]), `"ready": true`) {
		t.Fatalf("unexpected health output: %s", resultText(t, resps[1]))
	}
	if !strings.Contains(resultText(t, resps[2]), `"trustDomain": "domain-a.test"`) {
		t.Fatalf("unexpected bundle output: %s", resultText(t, resps[2]))
	}
}

func TestToolDelegationsFilters(t *testing.T) {
	ts := mockAtlas(t)
	srv := NewServer(NewClient(ts.URL, ""))
	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atlas_delegations","arguments":{"revoked":"false","principal":"orders"}}}`,
	)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}
	txt := resultText(t, resps[0])
	if !strings.Contains(txt, "principal=orders") || !strings.Contains(txt, "revoked=false") {
		t.Fatalf("expected forwarded query parameters, got: %s", txt)
	}
}

func TestPingAndParseError(t *testing.T) {
	srv := NewServer(NewClient("http://127.0.0.1:1", ""))
	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{not-valid-json`,
	)
	if len(resps) != 2 {
		t.Fatalf("want 2 responses, got %d", len(resps))
	}
	if resps[0].Error != nil {
		t.Fatalf("ping should succeed, got error %+v", resps[0].Error)
	}
	if resps[1].Error == nil || resps[1].Error.Code != -32700 {
		t.Fatalf("malformed JSON expected -32700 parse error, got %+v", resps[1])
	}
}

func TestToolsMissingRequiredArguments(t *testing.T) {
	srv := NewServer(NewClient("http://127.0.0.1:1", ""))
	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atlas_issue","arguments":{"principal":"spiffe://a/p"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atlas_verify","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atlas_revoke","arguments":{}}}`,
	)
	if len(resps) != 3 {
		t.Fatalf("want 3 responses, got %d", len(resps))
	}
	for i, r := range resps {
		raw, _ := json.Marshal(r.Result)
		if !strings.Contains(string(raw), `"isError":true`) {
			t.Fatalf("resp %d expected isError:true, got %s", i, raw)
		}
	}
}
