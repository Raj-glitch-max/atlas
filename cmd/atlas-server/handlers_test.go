package main

import (
	"encoding/json"
	"net/http"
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
