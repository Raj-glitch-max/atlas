package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mockResourceServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/graph", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"nodes": []any{}, "edges": []any{map[string]any{"from": "a", "to": "b"}}})
	})
	mux.HandleFunc("/delegations", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"delegations": []any{map[string]any{"instance": "inst-1"}}})
	})
	mux.HandleFunc("/audit", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"events": []any{map[string]any{"type": "issue"}}})
	})
	mux.HandleFunc("/stats", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issued": 1})
	})
	mux.HandleFunc("/bundle", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"version": 1})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func TestResourcesListAndRead(t *testing.T) {
	ts := mockResourceServer(t)
	srv := NewServer(NewClient(ts.URL, ""))
	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"atlas://graph"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"atlas://stats"}}`,
	)
	if len(resps) != 3 {
		t.Fatalf("want 3 responses, got %d", len(resps))
	}
	listRaw, _ := json.Marshal(resps[0].Result)
	for _, uri := range []string{"atlas://graph", "atlas://delegations", "atlas://audit", "atlas://stats", "atlas://bundle"} {
		if !strings.Contains(string(listRaw), uri) {
			t.Fatalf("resources/list missing %s: %s", uri, listRaw)
		}
	}
	gRaw, _ := json.Marshal(resps[1].Result)
	if !strings.Contains(string(gRaw), `"from": "a"`) && !strings.Contains(string(gRaw), `"from\": \"a\"`) {
		t.Fatalf("resources/read graph missing edge: %s", gRaw)
	}
	sRaw, _ := json.Marshal(resps[2].Result)
	if !strings.Contains(string(sRaw), "issued") {
		t.Fatalf("resources/read stats missing issued: %s", sRaw)
	}
}

func TestResourcesUnknownURIAndMissingParams(t *testing.T) {
	ts := mockResourceServer(t)
	srv := NewServer(NewClient(ts.URL, ""))
	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"atlas://nope"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{}}`,
	)
	if len(resps) != 2 {
		t.Fatalf("want 2 responses, got %d", len(resps))
	}
	for i, r := range resps {
		if r.Error == nil || r.Error.Code != -32602 {
			t.Fatalf("resp %d expected -32602 invalid params, got %+v", i, r)
		}
	}
}
