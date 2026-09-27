package atlas

import (
	"encoding/base64"
	"testing"
)

func TestInspectRecordAndScope(t *testing.T) {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256","kid":"k1","typ":"atlas-record+jws"}`))
	pl := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"spiffe://a/p","act":{"sub":"spiffe://b/d"},"scope":["read:orders","write:audit"]}`))
	rec := hdr + "." + pl + ".c2ln"

	ins, err := InspectRecord(rec)
	if err != nil {
		t.Fatalf("InspectRecord: %v", err)
	}
	if ins.Verified {
		t.Fatal("InspectRecord must always report Verified=false")
	}
	if ins.Header["alg"] != "ES256" || len(ins.Scope) != 2 || ins.SignatureBytes != 4 {
		t.Fatalf("unexpected inspected record: %+v", ins)
	}
	if !RecordGrantsScope(rec, "read:orders") || RecordGrantsScope(rec, "admin:all") || RecordGrantsScope(rec, "") {
		t.Fatal("RecordGrantsScope mismatch")
	}
	if _, err := InspectRecord("only.two"); err == nil {
		t.Fatal("expected error on 2-segment token")
	}
	arr := base64.RawURLEncoding.EncodeToString([]byte(`[1,2,3]`))
	if _, err := InspectRecord(hdr + "." + arr + ".sig"); err == nil {
		t.Fatal("expected error when payload is not a JSON object")
	}
}
