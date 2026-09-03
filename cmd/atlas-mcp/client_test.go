package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMCPClientHeadersAndNewEndpoints(t *testing.T) {
	var gotAuth, gotSession, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotSession = r.Header.Get("X-Atlas-Session")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "k-secret").WithSession("0123456789abcdef0123456789abcdef")
	ctx := context.Background()

	if _, err := c.Stats(ctx); err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if gotAuth != "Bearer k-secret" || gotSession != "0123456789abcdef0123456789abcdef" || gotPath != "/stats" {
		t.Fatalf("unexpected headers/path: auth=%q session=%q path=%q", gotAuth, gotSession, gotPath)
	}
	if _, err := c.Ready(ctx); err != nil || gotPath != "/readyz" {
		t.Fatalf("Ready: err=%v path=%q", err, gotPath)
	}
	if _, err := c.Bundle(ctx); err != nil || gotPath != "/bundle" {
		t.Fatalf("Bundle: err=%v path=%q", err, gotPath)
	}
	if _, err := c.DelegationByID(ctx, "inst-42"); err != nil || gotPath != "/delegations/inst-42" {
		t.Fatalf("DelegationByID: err=%v path=%q", err, gotPath)
	}
}
