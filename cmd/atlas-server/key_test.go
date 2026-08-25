package main

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOrCreateKeyLifecycleAndValidation(t *testing.T) {
	// Empty path generates an ephemeral P-256 key.
	eph, err := loadOrCreateKey("")
	if err != nil || eph.Curve != elliptic.P256() {
		t.Fatalf("ephemeral key failed: %v", err)
	}

	// Non-existent nested path creates parent dir and persists key.
	keyPath := filepath.Join(t.TempDir(), "nested", "authority.key")
	k1, err := loadOrCreateKey(keyPath)
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	k2, err := loadOrCreateKey(keyPath)
	if err != nil {
		t.Fatalf("reload key: %v", err)
	}
	if !k1.Equal(k2) {
		t.Fatal("reloaded key does not match created key")
	}

	// Non-PEM file rejected.
	badPEM := filepath.Join(t.TempDir(), "bad.pem")
	_ = os.WriteFile(badPEM, []byte("not pem data"), 0o600)
	if _, err := loadOrCreateKey(badPEM); err == nil || !strings.Contains(err.Error(), "not PEM-encoded") {
		t.Fatalf("expected PEM error, got %v", err)
	}

	// Wrong curve (P-384) rejected.
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	der384, _ := x509.MarshalPKCS8PrivateKey(p384)
	p384Path := filepath.Join(t.TempDir(), "p384.key")
	_ = os.WriteFile(p384Path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der384}), 0o600)
	if _, err := loadOrCreateKey(p384Path); err == nil || !strings.Contains(err.Error(), "P-256") {
		t.Fatalf("expected P-256 curve error, got %v", err)
	}

	// Non-ECDSA (Ed25519) rejected.
	_, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	derEd, _ := x509.MarshalPKCS8PrivateKey(edPriv)
	edPath := filepath.Join(t.TempDir(), "ed.key")
	_ = os.WriteFile(edPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: derEd}), 0o600)
	if _, err := loadOrCreateKey(edPath); err == nil || !strings.Contains(err.Error(), "not an ECDSA key") {
		t.Fatalf("expected non-ECDSA error, got %v", err)
	}
}
