package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Raj-glitch-max/atlas/internal/workload"
)

const version = "0.1.0-dev"

func main() {
	// Every flag falls back to an ATLAS_* environment variable, so the same
	// binary is configured by flags in dev and by env in a container/orchestrator
	// (precedence: an explicitly-set flag wins over env, which wins over config
	// file, which wins over default).
	cfgPath := flag.String("config", envOr("ATLAS_CONFIG", ""), "optional path to a JSON configuration file")
	addr := flag.String("addr", defaultAddr(), "listen address (PaaS: set PORT and this binds 0.0.0.0:$PORT)")
	domain := flag.String("trust-domain", envOr("ATLAS_TRUST_DOMAIN", "domain-a.test"), "server trust domain (issued principals must belong to it)")
	store := flag.String("store", envOr("ATLAS_STORE", ""), "path to a durable state file (default: in-memory only)")
	keyPath := flag.String("key", envOr("ATLAS_KEY", ""), "path to the authority key (PEM); created if absent. Needed for records to survive restarts")
	apiKey := flag.String("api-key", envOr("ATLAS_API_KEY", ""), "if set, all operational endpoints (except /health) require Authorization: Bearer <key>")
	grant := flag.String("grant", envOr("ATLAS_GRANT", ""), "comma-separated scopes a principal may delegate (default: a built-in demo set)")
	permissionsFile := flag.String("permissions", envOr("ATLAS_PERMISSIONS", ""), "path to JSON file mapping SPIFFE IDs to permission sets (per-principal attenuation)")
	mode := flag.String("mode", envOr("ATLAS_MODE", "open"), "issuance mode: open (default), strict (principal must have permissions), sandbox (self-delegation only)")
	maxTTL := flag.Duration("max-ttl", envDuration("ATLAS_MAX_TTL", defaultMaxTTL), "maximum delegation TTL on issuance (ceiling: 720h / 30d)")
	sandbox := flag.Bool("sandbox", envBool("ATLAS_SANDBOX", false), "enable public sandbox mode (/session endpoint, 60 RPM default rate limit, lower session caps)")
	prod := flag.Bool("prod", envBool("ATLAS_PROD", false), "enforce fail-closed production requirements (-api-key, -key, -store required; also implied when PORT is set)")
	allowOrigin := flag.String("allow-origin", envOr("ATLAS_ALLOW_ORIGIN", ""), "CORS allowed origin for browser clients (default: none — CORS headers omitted unless set)")
	trustProxy := flag.Bool("trust-proxy", envBool("ATLAS_TRUST_PROXY", false), "derive the client IP from X-Forwarded-For (REQUIRED behind a PaaS/CDN, unsafe when exposed directly)")
	rateLimit := flag.Int("rate-limit", envInt("ATLAS_RATE_LIMIT", 0), "per-IP requests/min on /issue, /revoke, /verify, /session (0 = unlimited; sandbox defaults to 60)")
	tlsCert := flag.String("tls-cert", envOr("ATLAS_TLS_CERT", ""), "path to a TLS certificate (PEM); enables HTTPS when set with -tls-key")
	tlsKey := flag.String("tls-key", envOr("ATLAS_TLS_KEY", ""), "path to the TLS private key (PEM)")

	// mTLS / SPIFFE Workload API flags (socket configured via SPIFFE_ENDPOINT_SOCKET)
	mtls := flag.Bool("mtls", envBool("ATLAS_MTLS", false), "enable mTLS using SPIFFE Workload API (uses SPIFFE_ENDPOINT_SOCKET)")
	requirePresenter := flag.Bool("require-presenter", envBool("ATLAS_REQUIRE_PRESENTER", false), "require presenter SPIFFE ID (from mTLS peer cert) to match delegate (defaults to true when -mtls is enabled)")

	logReq := flag.Bool("log-requests", envBool("ATLAS_LOG_REQUESTS", true), "emit a structured access log line per request")
	logVerbose := flag.Bool("log-verbose", envBool("ATLAS_LOG_VERBOSE", false), "also log health/readyz/metrics probe traffic")
	revWindow := flag.Duration("revocation-r", envDuration("ATLAS_REVOCATION_R", 2*time.Second), "revocation freshness bound R (e.g. 2s, 10s)")
	flag.Parse()

	fc, err := loadFileConfig(*cfgPath)
	if err != nil {
		log.Fatalf("atlas-server: %v", err)
	}
	setFlags := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	var grantSet []string
	if fc != nil {
		if fc.Addr != "" && !setFlags["addr"] && os.Getenv("ATLAS_ADDR") == "" && os.Getenv("PORT") == "" {
			*addr = fc.Addr
		}
		if fc.TrustDomain != "" && !setFlags["trust-domain"] && os.Getenv("ATLAS_TRUST_DOMAIN") == "" {
			*domain = fc.TrustDomain
		}
		if fc.Store != "" && !setFlags["store"] && os.Getenv("ATLAS_STORE") == "" {
			*store = fc.Store
		}
		if fc.Key != "" && !setFlags["key"] && os.Getenv("ATLAS_KEY") == "" {
			*keyPath = fc.Key
		}
		if fc.APIKey != "" && !setFlags["api-key"] && os.Getenv("ATLAS_API_KEY") == "" {
			*apiKey = fc.APIKey
		}
		if len(fc.Grant) > 0 && !setFlags["grant"] && os.Getenv("ATLAS_GRANT") == "" {
			grantSet = append(grantSet, fc.Grant...)
		}
		if fc.AllowOrigin != "" && !setFlags["allow-origin"] && os.Getenv("ATLAS_ALLOW_ORIGIN") == "" {
			*allowOrigin = fc.AllowOrigin
		}
		if fc.TrustProxy != nil && !setFlags["trust-proxy"] && os.Getenv("ATLAS_TRUST_PROXY") == "" {
			*trustProxy = *fc.TrustProxy
		}
		if fc.RateLimit != nil && !setFlags["rate-limit"] && os.Getenv("ATLAS_RATE_LIMIT") == "" {
			*rateLimit = *fc.RateLimit
		}
		if fc.TLSCert != "" && !setFlags["tls-cert"] && os.Getenv("ATLAS_TLS_CERT") == "" {
			*tlsCert = fc.TLSCert
		}
		if fc.TLSKey != "" && !setFlags["tls-key"] && os.Getenv("ATLAS_TLS_KEY") == "" {
			*tlsKey = fc.TLSKey
		}
		if fc.LogRequests != nil && !setFlags["log-requests"] && os.Getenv("ATLAS_LOG_REQUESTS") == "" {
			*logReq = *fc.LogRequests
		}
		if fc.LogVerbose != nil && !setFlags["log-verbose"] && os.Getenv("ATLAS_LOG_VERBOSE") == "" {
			*logVerbose = *fc.LogVerbose
		}
		if fc.RevocationWindow != "" && !setFlags["revocation-r"] && os.Getenv("ATLAS_REVOCATION_R") == "" {
			d, err := time.ParseDuration(fc.RevocationWindow)
			if err != nil {
				log.Fatalf("atlas-server: invalid revocationR %q in config: %v", fc.RevocationWindow, err)
			}
			*revWindow = d
		}
		if fc.RequirePresenter != nil && !setFlags["require-presenter"] && os.Getenv("ATLAS_REQUIRE_PRESENTER") == "" {
			*requirePresenter = *fc.RequirePresenter
		}
	}
	if *mtls && !setFlags["require-presenter"] && os.Getenv("ATLAS_REQUIRE_PRESENTER") == "" && (fc == nil || fc.RequirePresenter == nil) {
		*requirePresenter = true
	}

	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("atlas-server: -tls-cert and -tls-key must be provided together")
	}
	if *mtls && (*tlsCert != "" || *tlsKey != "") {
		log.Fatal("atlas-server: -mtls cannot be used with -tls-cert/-tls-key")
	}

	isProd := !*sandbox && (*prod || os.Getenv("PORT") != "")
	if isProd {
		if *apiKey == "" {
			log.Fatal("atlas-server: production mode requires -api-key (ATLAS_API_KEY)")
		}
		if *keyPath == "" {
			log.Fatal("atlas-server: production mode requires -key (ATLAS_KEY) for key persistence")
		}
		if *store == "" {
			log.Fatal("atlas-server: production mode requires -store (ATLAS_STORE) for durable state")
		}
	} else if *sandbox {
		if os.Getenv("PORT") != "" && *allowOrigin == "" {
			log.Fatal("atlas-server: sandbox mode with PORT set requires explicit -allow-origin (ATLAS_ALLOW_ORIGIN)")
		}
		log.Printf("atlas-server: SANDBOX mode enabled (/session active, 60 RPM default limit, /metrics disabled unless -api-key is set)")
	} else if *apiKey == "" || *keyPath == "" || *store == "" {
		log.Printf("atlas-server: WARNING — running in local dev mode without -api-key/-key/-store; NOT safe for production (set -prod or PORT to fail closed)")
	}
	if *grant != "" {
		grantSet = nil
		for _, s := range strings.Split(*grant, ",") {
			if s = strings.TrimSpace(s); s != "" {
				grantSet = append(grantSet, s)
			}
		}
	}
	app, err := NewApp(Config{
		Domain:           *domain,
		StorePath:        *store,
		KeyPath:          *keyPath,
		APIKey:           *apiKey,
		Grant:            grantSet,
		PermissionsFile:  *permissionsFile,
		Mode:             *mode,
		MaxTTL:           *maxTTL,
		AllowOrigin:      *allowOrigin,
		RateLimitRPM:     *rateLimit,
		TrustProxy:       *trustProxy,
		LogRequests:      *logReq,
		LogVerbose:       *logVerbose,
		RevocationWindow: *revWindow,
		RequirePresenter: *requirePresenter,
		Prod:             isProd,
		Sandbox:          *sandbox,
	}, systemClock{})
	if err != nil {
		log.Fatalf("atlas-server: %v", err)
	}
	if *allowOrigin != "" {
		log.Printf("atlas-server: CORS pinned to origin %s", *allowOrigin)
	}
	if *rateLimit > 0 {
		src := "RemoteAddr"
		if *trustProxy {
			src = "X-Forwarded-For"
		}
		log.Printf("atlas-server: mutating endpoints rate-limited to %d req/min per client (client identified by %s)", *rateLimit, src)
		if !*trustProxy {
			log.Printf("atlas-server: NOTE -rate-limit without -trust-proxy behind a proxy limits ALL callers as one client")
		}
	}
	if *store != "" {
		log.Printf("atlas-server: durable store at %s", *store)
	}
	if *keyPath != "" {
		log.Printf("atlas-server: authority key at %s", *keyPath)
	}
	if *apiKey != "" {
		log.Printf("atlas-server: all operational endpoints (except /health) require a bearer token")
	}
	if *permissionsFile != "" {
		log.Printf("atlas-server: per-principal permissions from %s (mode: %s)", *permissionsFile, *mode)
	}
	if *requirePresenter {
		log.Printf("atlas-server: presenter binding ENFORCED (mTLS peer SPIFFE ID must match delegate)")
	}

	// Freshness refresher: re-sign the current revoked set every second so the
	// held snapshot never ages past the freshness bound R (= 2s) even when no
	// revocations occur.
	refreshEvery := app.revWindow / 2
	if refreshEvery < 100*time.Millisecond {
		refreshEvery = 100 * time.Millisecond
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		t := time.NewTicker(refreshEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := app.Refresh(); err != nil {
					log.Printf("atlas-server: snapshot refresh failed: %v", err)
				}
				if err := app.Flush(); err != nil {
					log.Printf("atlas-server: store flush failed: %v", err)
				}
			}
		}
	}()

	// Full timeouts, not just ReadHeaderTimeout.
	//
	// The 64 KiB body cap bounds total BYTES, but without ReadTimeout an
	// attacker can still trickle those bytes and hold a connection and its
	// goroutine indefinitely (slow-loris). WriteTimeout bounds a slow reader
	// doing the same on the response side, and IdleTimeout reaps keep-alive
	// connections that are doing nothing at all. Every one of these is a
	// resource an unauthenticated client should not be able to pin.
	srv := &http.Server{
		Addr:              *addr,
		Handler:           app.Router(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Configure mTLS if enabled
	if *mtls {
		ctx := context.Background()
		source, err := workload.NewWorkloadAPISource(ctx)
		if err != nil {
			log.Fatalf("atlas-server: failed to create Workload API source: %v", err)
		}
		defer source.Close()

		tlsConfig, err := source.TLSConfig()
		if err != nil {
			log.Fatalf("atlas-server: failed to create TLS config: %v", err)
		}
		srv.TLSConfig = tlsConfig

		// Start background goroutine to log SVID rotations
		go func() {
			for {
				select {
				case <-source.Done():
					return
				case svid := <-source.SVIDUpdates():
					log.Printf("atlas-server: SVID rotated, new ID: %s, expires: %s", svid.ID, svid.ExpiresAt().Format(time.RFC3339))
				}
			}
		}()
	}

	useTLS := *tlsCert != "" || *mtls
	go func() {
		scheme := "http"
		if useTLS {
			scheme = "https"
		}
		log.Printf("atlas-server %s listening on %s://%s  (trust domain %s, R=%s)", version, scheme, *addr, *domain, app.revWindow)
		var err error
		if useTLS {
			if *mtls {
				err = srv.ListenAndServeTLS("", "") // Uses srv.TLSConfig
			} else {
				err = srv.ListenAndServeTLS(*tlsCert, *tlsKey)
			}
		} else {
			err = srv.ListenAndServe()
		}
		if err != nil && err != http.ErrServerClosed {
			log.Fatalf("atlas-server: %v", err)
		}
	}()

	// Graceful shutdown.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	log.Println("atlas-server: shutting down…")
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Printf("atlas-server: shutdown: %v", err)
	}
	if err := app.Flush(); err != nil {
		log.Printf("atlas-server: final flush: %v", err)
	}
}

// defaultAddr resolves the listen address, in priority order:
//
//	ATLAS_ADDR  — explicit, wins outright
//	PORT        — the PaaS convention (Render, Heroku, Cloud Run).
//	              These platforms assign a port at runtime and route to the
//	              container's 0.0.0.0:$PORT; binding 127.0.0.1 makes the
//	              container unreachable and the health check fails with no
//	              useful error, so PORT implies 0.0.0.0.
//	127.0.0.1:8087 — local development: loopback only, never exposed by accident.
func defaultAddr() string {
	if v := os.Getenv("ATLAS_ADDR"); v != "" {
		return v
	}
	if p := os.Getenv("PORT"); p != "" {
		return "0.0.0.0:" + p
	}
	return "127.0.0.1:8087"
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}
