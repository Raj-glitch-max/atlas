package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPromptsListAndGet(t *testing.T) {
	srv := NewServer(NewClient("http://127.0.0.1:1", ""))
	resps := run(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"prompts/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"prompts/get","params":{"name":"delegate-least-privilege","arguments":{"principal":"spiffe://a/p","delegate":"spiffe://b/d","scope":"read:orders"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"prompts/get","params":{"name":"audit-revocations"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"prompts/get","params":{"name":"delegate-least-privilege","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"prompts/get","params":{"name":"missing"}}`,
	)
	if len(resps) != 5 {
		t.Fatalf("want 5 responses, got %d", len(resps))
	}
	listRaw, _ := json.Marshal(resps[0].Result)
	if !strings.Contains(string(listRaw), "delegate-least-privilege") || !strings.Contains(string(listRaw), "audit-revocations") {
		t.Fatalf("prompts/list missing prompts: %s", listRaw)
	}
	getRaw, _ := json.Marshal(resps[1].Result)
	if !strings.Contains(string(getRaw), "spiffe://a/p") || !strings.Contains(string(getRaw), "read:orders") {
		t.Fatalf("prompts/get render missing args: %s", getRaw)
	}
	audRaw, _ := json.Marshal(resps[2].Result)
	if !strings.Contains(string(audRaw), "atlas://delegations") {
		t.Fatalf("audit prompt unexpected: %s", audRaw)
	}
	if resps[3].Error == nil || resps[3].Error.Code != -32602 {
		t.Fatalf("missing required prompt arg expected -32602, got %+v", resps[3])
	}
	if resps[4].Error == nil || resps[4].Error.Code != -32602 {
		t.Fatalf("unknown prompt expected -32602, got %+v", resps[4])
	}
}
