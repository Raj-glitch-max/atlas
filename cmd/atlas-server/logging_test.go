package main

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAccessLogProbeFiltering(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	app, err := NewApp(Config{Domain: "domain-a.test", LogRequests: true, LogVerbose: false}, systemClock{})
	if err != nil {
		t.Fatal(err)
	}
	h := app.Router()

	for _, p := range []string{"/health", "/readyz", "/metrics"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
	}
	if buf.Len() != 0 {
		t.Fatalf("expected noisy probes to be suppressed when LogVerbose=false, got:\n%s", buf.String())
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/version", nil))
	if !strings.Contains(buf.String(), "atlas access: 200 GET /version") {
		t.Fatalf("expected /version access log line, got:\n%s", buf.String())
	}

	buf.Reset()
	appVerbose, err := NewApp(Config{Domain: "domain-a.test", LogRequests: true, LogVerbose: true}, systemClock{})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	appVerbose.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if !strings.Contains(buf.String(), "atlas access: 200 GET /health") {
		t.Fatalf("expected /health access log when LogVerbose=true, got:\n%s", buf.String())
	}
}
