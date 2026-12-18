package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
)

// Router builds the HTTP handler for the API.
// Production mode: CORS only when explicitly configured, auth on all operational endpoints (only /health public).
// Sandbox mode: /session enabled with rate limit + body cap, /metrics disabled unless API key is set.
func (a *App) Router() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", a.handleHealth)
	mux.HandleFunc("/readyz", a.only(http.MethodGet, a.maybeRequireAuth(a.handleReady)))
	mux.HandleFunc("/version", a.only(http.MethodGet, a.maybeRequireAuth(a.handleVersion)))

	// Mutating endpoints: always rate-limited, auth when APIKey is set
	mux.HandleFunc("/issue", a.only(http.MethodPost, a.limit(a.requireAuth(a.handleIssue))))
	mux.HandleFunc("/revoke", a.only(http.MethodPost, a.limit(a.requireAuth(a.handleRevoke))))
	// /verify: rate-limited always, auth when APIKey is set (production)
	mux.HandleFunc("/verify", a.only(http.MethodPost, a.limit(a.maybeRequireAuth(a.handleVerify))))

	// Read endpoints: auth when APIKey is set (production)
	mux.HandleFunc("/delegations", a.only(http.MethodGet, a.maybeRequireAuth(a.handleDelegations)))
	mux.HandleFunc("/delegations/", a.only(http.MethodGet, a.maybeRequireAuth(a.handleDelegationByID)))
	mux.HandleFunc("/audit", a.only(http.MethodGet, a.maybeRequireAuth(a.handleAudit)))
	mux.HandleFunc("/graph", a.only(http.MethodGet, a.maybeRequireAuth(a.handleGraph)))
	mux.HandleFunc("/stats", a.only(http.MethodGet, a.maybeRequireAuth(a.handleStats)))
	mux.HandleFunc("/bundle", a.only(http.MethodGet, a.maybeRequireAuth(a.handleBundle)))
	mux.HandleFunc("/activity", a.only(http.MethodGet, a.maybeRequireAuth(a.handleActivity)))

	// /backup and /metrics: auth-protected when APIKey is set; disabled in unauthenticated sandbox mode.
	if a.sandbox && a.apiKey == "" {
		mux.HandleFunc("/backup", a.only(http.MethodGet, func(w http.ResponseWriter, _ *http.Request) {
			writeErr(w, &apiError{Status: http.StatusForbidden, Message: "backup disabled in unauthenticated sandbox mode"})
		}))
		mux.HandleFunc("/metrics", a.only(http.MethodGet, func(w http.ResponseWriter, _ *http.Request) {
			writeErr(w, &apiError{Status: http.StatusForbidden, Message: "metrics disabled in unauthenticated sandbox mode"})
		}))
	} else {
		mux.HandleFunc("/backup", a.only(http.MethodGet, a.requireAuth(a.handleBackup)))
		mux.HandleFunc("/metrics", a.only(http.MethodGet, a.maybeRequireAuth(a.handleMetrics)))
	}

	// /session: only available in sandbox mode, rate-limited + body-capped
	if a.sandbox {
		mux.HandleFunc("/session", a.only(http.MethodPost, a.limit(a.handleSession)))
	}

	return a.accessLog(a.securityHeaders(a.cors(mux)))
}

// ---- middleware ----

func (a *App) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		switch r.URL.Path {
		case "/issue", "/bundle", "/backup", "/session":
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only emit CORS headers when explicitly configured.
		// Production default: no CORS header (fail-closed).
		if len(a.allowedOrigins) > 0 {
			origin := ""
			if len(a.allowedOrigins) == 1 {
				origin = a.allowedOrigins[0]
			} else if reqOrigin := r.Header.Get("Origin"); reqOrigin != "" {
				for _, allowed := range a.allowedOrigins {
					if allowed == "*" || allowed == reqOrigin {
						origin = allowed
						break
					}
				}
			}
			if len(a.allowedOrigins) > 1 || a.allowedOrigins[0] != "*" {
				w.Header().Add("Vary", "Origin")
			}
			if origin != "" {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, "+sessionHeader)
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) only(method string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			writeErr(w, &apiError{Status: 405, Message: "method not allowed; expected " + method})
			return
		}
		h(w, r)
	}
}

// requireAuth guards endpoints with a bearer token when one is configured.
// Constant-time compare avoids token timing leaks.
func (a *App) requireAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.apiKey != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(a.apiKey)) != 1 {
				a.authDenied.Add(1)
				writeErr(w, &apiError{Status: 401, Message: "unauthorized: a valid bearer token is required for this endpoint"})
				return
			}
		}
		h(w, r)
	}
}

// maybeRequireAuth applies requireAuth only when APIKey is set (production mode).
// In sandbox mode (no APIKey), endpoints are open for the demo playground.
func (a *App) maybeRequireAuth(h http.HandlerFunc) http.HandlerFunc {
	if a.apiKey == "" {
		return h
	}
	return a.requireAuth(h)
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, e *apiError) { writeJSON(w, e.Status, e) }

// maxBodyBytes caps every request body. A delegation record is ~500 bytes and
// the largest legitimate request (an issue with a long scope list) is well
// under a kilobyte, so 64 KiB is generous by two orders of magnitude while
// still bounding the damage.
//
// Without this cap /verify was an unauthenticated remote memory-exhaustion
// vector: the body is buffered and decoded, and measured amplification was
// ~4.5x (a 191 MB body took the server from 60 MB to 864 MB RSS; six
// concurrent requests reached 3.87 GB). No credential was required, and
// /verify is not behind the rate limiter, so a single client could OOM-kill a
// container at will.
const maxBodyBytes = 64 << 10

func decode(r *http.Request, w http.ResponseWriter, v any) *apiError {
	if r.Body == nil {
		return badRequest("empty request body")
	}
	// MaxBytesReader (rather than io.LimitReader) so the server also stops
	// READING past the limit and closes the connection, instead of politely
	// draining a body an attacker is still sending.
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return &apiError{
				Status:  http.StatusRequestEntityTooLarge,
				Message: fmt.Sprintf("request body exceeds the %d-byte limit", maxBodyBytes),
			}
		}
		return badRequest("invalid JSON: " + err.Error())
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return badRequest("invalid JSON: trailing data after request object")
	}
	return nil
}

// ---- handlers ----

func (a *App) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"status": "ok", "time": a.clock.Now().UTC()})
}

// handleReady is the orchestrator readiness probe (distinct from /health's
// liveness): it reports ready only when the engine can actually answer — a
// signed revocation snapshot is held and is within the freshness bound R.
// Kubernetes/Nomad route traffic on this, so it fails closed (503) while
// warming up or if the snapshot has aged out.
func (a *App) handleReady(w http.ResponseWriter, _ *http.Request) {
	a.def.mu.RLock()
	haveSnapshot := !a.def.lastAsOf.IsZero()
	a.def.mu.RUnlock()
	age := a.snapshotAge(a.def)
	ready := haveSnapshot && age <= a.revWindow
	body := map[string]any{
		"ready":             ready,
		"snapshotAgeSecond": age.Seconds(),
		"revocationR":       a.revWindow.String(),
	}
	if !ready {
		body["reason"] = "no fresh revocation snapshot yet"
		writeJSON(w, http.StatusServiceUnavailable, body)
		return
	}
	writeJSON(w, 200, body)
}

func (a *App) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"service":        "atlas-server",
		"version":        version,
		"trustDomain":    a.domain.Name(),
		"algorithm":      "ES256 (P-256)",
		"keyId":          a.keyID,
		"publicKey":      a.pubKeyHex,
		"revocationR":    a.revWindow.String(),
		"singleHop":      true,
		"federation":     "off",
		"key_persistent": a.keyPersistent,
	})
}

type issueReq struct {
	Principal  string   `json:"principal"`
	Delegate   string   `json:"delegate"`
	Scope      []string `json:"scope"`
	TTLSeconds int      `json:"ttlSeconds"`
}

// sessionForWrite resolves the session for mutating requests. In -sandbox mode,
// callers must provide a valid X-Atlas-Session header so isolated visitors
// cannot fall back to and mutate the shared default session.
func (a *App) sessionForWrite(r *http.Request) (*Session, *apiError) {
	if a.sandbox {
		id := r.Header.Get(sessionHeader)
		if !validSessionID(id) {
			return nil, badRequest("sandbox mode requires a valid 32-hex " + sessionHeader + " header")
		}
	}
	return a.sessionFor(r), nil
}

func (a *App) handleIssue(w http.ResponseWriter, r *http.Request) {
	var req issueReq
	if e := decode(r, w, &req); e != nil {
		writeErr(w, e)
		return
	}
	if req.Principal == "" || req.Delegate == "" || len(req.Scope) == 0 {
		writeErr(w, badRequest("principal, delegate, and a non-empty scope are required"))
		return
	}
	sess, e := a.sessionForWrite(r)
	if e != nil {
		writeErr(w, e)
		return
	}
	res, e := a.Issue(sess, req.Principal, req.Delegate, req.Scope, time.Duration(req.TTLSeconds)*time.Second)
	if e != nil {
		writeErr(w, e)
		return
	}
	writeJSON(w, 200, res)
}

type verifyReq struct {
	Record string `json:"record"`
}

func (a *App) handleVerify(w http.ResponseWriter, r *http.Request) {
	var req verifyReq
	if e := decode(r, w, &req); e != nil {
		writeErr(w, e)
		return
	}
	if req.Record == "" {
		writeErr(w, badRequest("record is required"))
		return
	}

	// Extract presenter SPIFFE ID from mTLS connection if available
	var presenter spiffeid.ID
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		peerCert := r.TLS.PeerCertificates[0]
		if id, err := x509svid.IDFromCert(peerCert); err == nil {
			presenter = id
		}
	}

	writeJSON(w, 200, a.Verify(a.sessionFor(r), req.Record, presenter))
}

type revokeReq struct {
	Instance string `json:"instance"`
}

func (a *App) handleRevoke(w http.ResponseWriter, r *http.Request) {
	var req revokeReq
	if e := decode(r, w, &req); e != nil {
		writeErr(w, e)
		return
	}
	if req.Instance == "" {
		writeErr(w, badRequest("instance is required"))
		return
	}
	sess, e := a.sessionForWrite(r)
	if e != nil {
		writeErr(w, e)
		return
	}
	if e := a.Revoke(sess, req.Instance); e != nil {
		writeErr(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"revoked": true, "instance": req.Instance, "asOf": a.clock.Now().UTC()})
}

func (a *App) handleDelegations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	revokedFilter := q.Get("revoked")
	if revokedFilter != "" && revokedFilter != "true" && revokedFilter != "false" {
		writeErr(w, badRequest("revoked filter must be 'true' or 'false'"))
		return
	}
	principalFilter := q.Get("principal")
	delegateFilter := q.Get("delegate")

	all := a.sessionFor(r).store.Delegations()
	if revokedFilter == "" && principalFilter == "" && delegateFilter == "" {
		writeJSON(w, 200, map[string]any{"delegations": all})
		return
	}
	filtered := make([]*Delegation, 0, len(all))
	for _, d := range all {
		if revokedFilter == "true" && !d.Revoked {
			continue
		}
		if revokedFilter == "false" && d.Revoked {
			continue
		}
		if principalFilter != "" && !strings.Contains(d.Principal, principalFilter) {
			continue
		}
		if delegateFilter != "" && !strings.Contains(d.Delegate, delegateFilter) {
			continue
		}
		filtered = append(filtered, d)
	}
	writeJSON(w, 200, map[string]any{"delegations": filtered})
}

func (a *App) handleDelegationByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/delegations/")
	if id == "" || strings.Contains(id, "/") {
		writeErr(w, &apiError{Status: http.StatusNotFound, Message: "delegation not found"})
		return
	}
	d, ok := a.sessionFor(r).store.GetDelegation(id)
	if !ok {
		writeErr(w, &apiError{Status: http.StatusNotFound, Message: "delegation not found: " + id})
		return
	}
	writeJSON(w, 200, d)
}

func (a *App) handleAudit(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if q := r.URL.Query().Get("limit"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 {
			writeErr(w, badRequest("limit must be a positive integer"))
			return
		}
		if n > 1000 {
			n = 1000
		}
		limit = n
	}
	eventType := r.URL.Query().Get("type")
	events := a.sessionFor(r).store.AuditLog(limit)
	if eventType != "" {
		filtered := make([]AuditEvent, 0, len(events))
		for _, e := range events {
			if e.Type == eventType {
				filtered = append(filtered, e)
			}
		}
		events = filtered
	}
	writeJSON(w, 200, map[string]any{"events": events})
}

func (a *App) handleGraph(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.sessionFor(r).store.Graph())
}

// handleStats is a JSON metrics view for dashboards (the counters plus derived
// figures), complementing the Prometheus /metrics.
func (a *App) handleStats(w http.ResponseWriter, r *http.Request) {
	sess := a.sessionFor(r)
	m := sess.store.Snapshot()
	writeJSON(w, 200, map[string]any{
		"issued":            m.Issued,
		"revoked":           m.Revoked,
		"verified":          m.Verified,
		"accept":            m.Accept,
		"reject":            m.Reject,
		"inconclusive":      m.Inconclusive,
		"delegations":       len(sess.store.Delegations()),
		"snapshotAgeSecond": a.snapshotAge(sess).Seconds(),
		"trustDomain":       a.domain.Name(),
		"revocationR":       a.revWindow.String(),
	})
}

// handleBundle exports the relying-party trust bundle (trust material + the
// latest signed revocation snapshot) for offline verification.
func (a *App) handleBundle(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.Bundle(a.sessionFor(r)))
}

// handleBackup exports the session's schema-versioned state snapshot for
// operator backups (guarded by bearer auth when -api-key is configured).
func (a *App) handleBackup(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.sessionFor(r).store.ExportSnapshot())
}

// handleSession mints a fresh isolated session id. A browser client calls this
// once, stores the id, and sends it as X-Atlas-Session on every later request.
// Clients may equally generate their own 32-hex id; this endpoint exists so the
// UI does not have to depend on crypto.randomUUID availability.
func (a *App) handleSession(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if _, err := io.ReadAll(r.Body); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				writeErr(w, &apiError{
					Status:  http.StatusRequestEntityTooLarge,
					Message: fmt.Sprintf("request body exceeds the %d-byte limit", maxBodyBytes),
				})
				return
			}
			writeErr(w, badRequest("invalid request body: "+err.Error()))
			return
		}
	}
	id, err := newSessionID()
	if err != nil {
		writeErr(w, serverError("could not mint a session id: "+err.Error()))
		return
	}
	writeJSON(w, 200, map[string]any{
		"session":       id,
		"header":        sessionHeader,
		"idleTTLSecond": int(sessionIdleTTL.Seconds()),
		"note":          "send this as the " + sessionHeader + " header; your state is isolated and ephemeral",
	})
}

// handleActivity is the ONE cross-session surface: an aggregated, anonymized
// count of what the whole instance has done recently.
//
// It exposes counts and nothing else — no session ids, no SPIFFE IDs, no
// scopes, no instance ids, no addresses. A visitor can see that the system is
// being used without learning anything about who used it or how. Read-only by
// construction: there is no per-session detail behind this endpoint to leak.
func (a *App) handleActivity(w http.ResponseWriter, _ *http.Request) {
	now := a.clock.Now()
	day := a.activity.countSince(now.Add(-24 * time.Hour))
	hour := a.activity.countSince(now.Add(-time.Hour))
	writeJSON(w, 200, map[string]any{
		"issuedToday":         day[actIssued],
		"verifiedToday":       day[actVerified],
		"revokedToday":        day[actRevoked],
		"issuedLastHour":      hour[actIssued],
		"verifiedLastHour":    hour[actVerified],
		"revocationsLastHour": hour[actRevoked],
		"liveSessions":        a.SessionCount(),
		"trustDomain":         a.domain.Name(),
		"asOf":                now.UTC(),
	})
}

// handleMetrics emits Prometheus text exposition format — the surface the
// atlas-lab telemetry (Prometheus + Grafana) scrapes.
func (a *App) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	m := a.def.store.Snapshot()
	age := a.snapshotAge(a.def).Seconds()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "# HELP atlas_verify_verdicts_total Verification verdicts by decision.\n")
	fmt.Fprintf(w, "# TYPE atlas_verify_verdicts_total counter\n")
	fmt.Fprintf(w, "atlas_verify_verdicts_total{decision=\"accept\"} %d\n", m.Accept)
	fmt.Fprintf(w, "atlas_verify_verdicts_total{decision=\"reject\"} %d\n", m.Reject)
	fmt.Fprintf(w, "atlas_verify_verdicts_total{decision=\"inconclusive\"} %d\n", m.Inconclusive)
	fmt.Fprintf(w, "# HELP atlas_issued_total Delegations issued.\n# TYPE atlas_issued_total counter\natlas_issued_total %d\n", m.Issued)
	fmt.Fprintf(w, "# HELP atlas_revoked_total Revocations recorded.\n# TYPE atlas_revoked_total counter\natlas_revoked_total %d\n", m.Revoked)
	fmt.Fprintf(w, "# HELP atlas_verified_total Verifications performed.\n# TYPE atlas_verified_total counter\natlas_verified_total %d\n", m.Verified)
	fmt.Fprintf(w, "# HELP atlas_revocation_snapshot_age_seconds Age of the held signed revocation snapshot.\n")
	fmt.Fprintf(w, "# TYPE atlas_revocation_snapshot_age_seconds gauge\natlas_revocation_snapshot_age_seconds %.3f\n", age)

	h := a.def.store.LatencySnapshot()
	fmt.Fprintf(w, "# HELP atlas_verify_latency_seconds Verification latency.\n")
	fmt.Fprintf(w, "# TYPE atlas_verify_latency_seconds histogram\n")
	for i, ub := range h.Bounds {
		fmt.Fprintf(w, "atlas_verify_latency_seconds_bucket{le=\"%g\"} %d\n", ub, h.Cumulative[i])
	}
	fmt.Fprintf(w, "atlas_verify_latency_seconds_bucket{le=\"+Inf\"} %d\n", h.Total)
	fmt.Fprintf(w, "atlas_verify_latency_seconds_sum %g\n", h.Sum)
	fmt.Fprintf(w, "atlas_verify_latency_seconds_count %d\n", h.Total)
	fmt.Fprintf(w, "# HELP atlas_sessions_active Currently live isolated sandbox sessions.\n# TYPE atlas_sessions_active gauge\natlas_sessions_active %d\n", a.SessionCount())
	fmt.Fprintf(w, "# HELP atlas_rate_limited_total Requests rejected by per-IP rate limiting.\n# TYPE atlas_rate_limited_total counter\natlas_rate_limited_total %d\n", a.rateLimited.Load())
	fmt.Fprintf(w, "# HELP atlas_auth_denied_total Requests rejected due to missing or invalid bearer token.\n# TYPE atlas_auth_denied_total counter\natlas_auth_denied_total %d\n", a.authDenied.Load())
}
