package atlas

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// InspectedRecord is the unverified header and claims decoded locally from a
// compact JWS delegation record. Callers MUST still pass the record to Verify
// before trusting any claim.
type InspectedRecord struct {
	Header         map[string]any `json:"header"`
	Claims         map[string]any `json:"claims"`
	Scope          []string       `json:"scope"`
	SignatureBytes int            `json:"signatureBytes"`
	Verified       bool           `json:"verified"`
}

// InspectRecord decodes a compact JWS record's header and payload locally
// without verifying the signature.
func InspectRecord(rec string) (*InspectedRecord, error) {
	parts := strings.Split(strings.TrimSpace(rec), ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("atlas: not a compact JWS (expected 3 dot-separated segments)")
	}
	decodeObj := func(seg, label string) (map[string]any, []byte, error) {
		raw, err := base64.RawURLEncoding.DecodeString(seg)
		if err != nil {
			return nil, nil, fmt.Errorf("atlas: bad %s base64url: %w", label, err)
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return nil, nil, fmt.Errorf("atlas: %s is not a JSON object", label)
		}
		return obj, raw, nil
	}
	hdr, _, err := decodeObj(parts[0], "header")
	if err != nil {
		return nil, err
	}
	claims, rawClaims, err := decodeObj(parts[1], "payload")
	if err != nil {
		return nil, err
	}
	var sc struct {
		Scope []string `json:"scope"`
	}
	_ = json.Unmarshal(rawClaims, &sc)
	return &InspectedRecord{
		Header:         hdr,
		Claims:         claims,
		Scope:          sc.Scope,
		SignatureBytes: len(parts[2]),
		Verified:       false,
	}, nil
}

// RecordGrantsScope reports whether the record's scope claim contains required.
// Only meaningful after Verify has returned Accept.
func RecordGrantsScope(rec, required string) bool {
	if required == "" {
		return false
	}
	ins, err := InspectRecord(rec)
	if err != nil {
		return false
	}
	for _, s := range ins.Scope {
		if s == required {
			return true
		}
	}
	return false
}
