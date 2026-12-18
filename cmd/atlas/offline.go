package main

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Raj-glitch-max/atlas/internal/record"
	"github.com/Raj-glitch-max/atlas/internal/revstatus"
	"github.com/Raj-glitch-max/atlas/internal/truststore"
	"github.com/Raj-glitch-max/atlas/internal/verify"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
)

// Offline verification: `atlas verify --offline --bundle trust.json <record|->`
// composes the REAL Verification Core locally — no server, no network. This is
// the product's core claim made physical: kill the network and verification
// still answers; it fails closed once the bundle's revocation snapshot is
// older than your own staleness budget (--max-staleness = the relying party's
// policy R).
//
// The bundle is tamper-evident: the revocation snapshot's ECDSA signature is
// re-verified on import (a doctored bundle is refused), and record signatures
// are checked against the bundled trust material as always.

// bundleFile mirrors cmd/atlas-server's BundleDTO wire shape.
type bundleFile struct {
	Version     int               `json:"version"`
	TrustDomain string            `json:"trustDomain"`
	Keys        map[string]string `json:"keys"`
	Revocation  struct {
		ListID  string    `json:"listId"`
		AsOf    time.Time `json:"asOf"`
		Revoked []string  `json:"revoked"`
		Sig     []byte    `json:"sig"`
	} `json:"revocation"`
	ExportedAt time.Time `json:"exportedAt"`
}

// offlineRevAdapter bridges revstatus.Provider onto verify's port — the same
// composition glue every Atlas relying party wires (AD-020).
type offlineRevAdapter struct{ p revstatus.Provider }

func (a offlineRevAdapter) StatusOf(instance record.InstanceID) verify.RevocationStatus {
	ans := a.p.StatusOf(instance)
	var st verify.RevocationState
	switch ans.State {
	case revstatus.NotObservedRevoked:
		st = verify.NotObservedRevoked
	case revstatus.ObservablyRevoked:
		st = verify.ObservablyRevoked
	default:
		st = verify.Indeterminate
	}
	return verify.RevocationStatus{State: st, AsOf: ans.AsOf}
}

// cmdBundle fetches the trust bundle from the server and writes it to a file.
func cmdBundle(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("bundle", flag.ContinueOnError)
	fs.SetOutput(out)
	output := fs.String("o", "trust-bundle.json", "output file")
	asJSON := fs.Bool("json", false, "output structured JSON")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	var raw json.RawMessage
	if err := c.do(http.MethodGet, "/bundle", nil, &raw); err != nil {
		fmt.Fprintln(out, "bundle failed:", err)
		return exitError
	}
	var pretty map[string]any
	_ = json.Unmarshal(raw, &pretty)
	buf, _ := json.MarshalIndent(pretty, "", "  ")
	if err := os.WriteFile(*output, buf, 0o600); err != nil {
		fmt.Fprintln(out, "bundle: write:", err)
		return exitError
	}
	var b bundleFile
	_ = json.Unmarshal(raw, &b)
	if *asJSON {
		return writeJSON(out, map[string]any{
			"path":        *output,
			"trustDomain": b.TrustDomain,
			"keys":        len(b.Keys),
			"revoked":     len(b.Revocation.Revoked),
			"asOf":        b.Revocation.AsOf,
		})
	}
	fmt.Fprintf(out, "wrote %s\n", *output)
	fmt.Fprintf(out, "  trust domain   %s\n", b.TrustDomain)
	fmt.Fprintf(out, "  keys           %d\n", len(b.Keys))
	fmt.Fprintf(out, "  revoked        %d (snapshot as-of %s)\n", len(b.Revocation.Revoked), b.Revocation.AsOf.Format(time.RFC3339))
	fmt.Fprintln(out, "\nverify offline with:\n  atlas verify --offline --bundle", *output, "<record|->")
	return exitOK
}

type loadedBundle struct {
	file     bundleFile
	trust    *truststore.Store
	provider *revstatus.SignedSetProvider
}

// loadAndValidateBundle reads a trust bundle file, parses its PKIX ECDSA keys,
// and re-verifies the revocation snapshot signature on ingest.
func loadAndValidateBundle(bundlePath string) (*loadedBundle, error) {
	raw, err := record.ReadBundleFile(bundlePath)
	if err != nil {
		return nil, fmt.Errorf("read bundle: %w", err)
	}
	var b bundleFile
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, fmt.Errorf("bad bundle JSON: %w", err)
	}
	if b.Version != 1 {
		return nil, fmt.Errorf("unsupported bundle version %d", b.Version)
	}
	td, err := spiffeid.TrustDomainFromString(b.TrustDomain)
	if err != nil {
		return nil, fmt.Errorf("bundle trust domain: %w", err)
	}
	keys := map[string]*ecdsa.PublicKey{}
	for kid, b64 := range b.Keys {
		der, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, fmt.Errorf("key %s: %w", kid, err)
		}
		pub, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, fmt.Errorf("key %s: %w", kid, err)
		}
		ek, ok := pub.(*ecdsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("key %s is not ECDSA", kid)
		}
		keys[kid] = ek
	}
	tm, err := record.NewTrustMaterial(td, keys)
	if err != nil {
		return nil, fmt.Errorf("trust material: %w", err)
	}
	trust := truststore.New()
	if err := trust.Provision(tm, time.Now()); err != nil {
		return nil, fmt.Errorf("provision: %w", err)
	}
	revoked := make([]record.InstanceID, 0, len(b.Revocation.Revoked))
	for _, s := range b.Revocation.Revoked {
		id, err := record.InstanceIDFromString(s)
		if err != nil {
			return nil, fmt.Errorf("bundle revoked entry: %w", err)
		}
		revoked = append(revoked, id)
	}
	snap := revstatus.SignedRevokedSet{
		ListID: b.Revocation.ListID, AsOf: b.Revocation.AsOf,
		Revoked: revoked, Sig: b.Revocation.Sig,
	}
	var provider *revstatus.SignedSetProvider
	var ingestErr error
	for _, pub := range keys {
		p := revstatus.NewSignedSetProvider(pub, b.Revocation.ListID)
		if _, err := p.Ingest(snap); err == nil {
			provider = p
			break
		} else {
			ingestErr = err
		}
	}
	if provider == nil {
		return nil, fmt.Errorf("REFUSING bundle — %w", ingestErr)
	}
	return &loadedBundle{file: b, trust: trust, provider: provider}, nil
}

// verifyOffline runs the real Verification Core against a record using only
// the bundle — no server, no network. When requireScope is non-empty it also
// applies the authorization gate (valid AND grants the action).
func verifyOffline(out io.Writer, bundlePath, rec string, maxStaleness time.Duration, requireScope string) int {
	return verifyOfflineWithOptions(out, bundlePath, rec, maxStaleness, requireScope, spiffeid.ID{}, false, false, false)
}

func verifyOfflineWithOptions(out io.Writer, bundlePath, rec string, maxStaleness time.Duration, requireScope string, presenter spiffeid.ID, requirePresenter, asJSON, quiet bool) int {
	lb, err := loadAndValidateBundle(bundlePath)
	if err != nil {
		fmt.Fprintln(out, "offline verify:", err)
		return exitError
	}
	b, trust, provider := lb.file, lb.trust, lb.provider

	// The real Verification Core, composed locally. --max-staleness is the
	// relying party's own freshness policy (R).
	policy, err := verify.NewPolicy(maxStaleness, 30*time.Second, requirePresenter)
	if err != nil {
		fmt.Fprintln(out, "offline verify: policy:", err)
		return exitError
	}
	v, err := verify.NewVerifier(policy, trust, offlineRevAdapter{p: provider}, sysClock{})
	if err != nil {
		fmt.Fprintln(out, "offline verify:", err)
		return exitError
	}
	start := time.Now()
	verdict, trace := v.Verify([]byte(rec), presenter)
	elapsed := time.Since(start)
	snapAge := time.Since(b.Revocation.AsOf)

	code, authorized, reason := evaluateScopeGate(rec, requireScope, verdict.IsAccept())
	cs := make([]string, 0, len(verdict.Causes))
	for _, c := range verdict.Causes {
		cs = append(cs, c.String())
	}

	if asJSON {
		decision := "inconclusive"
		switch {
		case verdict.IsAccept():
			decision = "accept"
		case verdict.Decision == verify.Reject:
			decision = "reject"
		}
		traceEntries := make([]traceEntry, 0, len(trace.Entries))
		for _, e := range trace.Entries {
			traceEntries = append(traceEntries, traceEntry{
				Check:   string(e.Check),
				Outcome: e.Outcome.String(),
				Cause:   e.Cause.String(),
				Detail:  e.Detail,
			})
		}
		payload := struct {
			Mode             string       `json:"mode"`
			Decision         string       `json:"decision"`
			Accept           bool         `json:"accept"`
			Causes           []string     `json:"causes"`
			Trace            []traceEntry `json:"trace"`
			LatencyMicros    int64        `json:"latencyMicros"`
			SnapshotAgeMs    int64        `json:"snapshotAgeMs"`
			MaxStalenessMs   int64        `json:"maxStalenessMs"`
			RequiredScope    string       `json:"requiredScope,omitempty"`
			Authorized       *bool        `json:"authorized,omitempty"`
			AuthorizationErr string       `json:"reason,omitempty"`
		}{
			Mode:           "offline",
			Decision:       decision,
			Accept:         verdict.IsAccept(),
			Causes:         cs,
			Trace:          traceEntries,
			LatencyMicros:  elapsed.Microseconds(),
			SnapshotAgeMs:  snapAge.Milliseconds(),
			MaxStalenessMs: maxStaleness.Milliseconds(),
		}
		if requireScope != "" {
			payload.RequiredScope = requireScope
			payload.Authorized = &authorized
			if !authorized {
				payload.AuthorizationErr = reason
			}
		}
		if writeJSON(out, payload) != exitOK {
			return exitError
		}
		return code
	}
	if quiet {
		return code
	}

	label := "INCONCLUSIVE"
	switch {
	case verdict.IsAccept():
		label = "ACCEPT"
	case verdict.Decision == verify.Reject:
		label = "REJECT"
	}
	fmt.Fprintf(out, "%s  (offline · %s · snapshot age %s / budget %s)",
		label, elapsed.Round(time.Microsecond), snapAge.Round(time.Millisecond), maxStaleness)
	if len(cs) > 0 {
		fmt.Fprintf(out, "  %s", strings.Join(cs, ", "))
	}
	fmt.Fprintln(out)
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	for _, e := range trace.Entries {
		cause := e.Cause.String()
		if cause == "None" || cause == "" {
			cause = "—"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", string(e.Check), e.Outcome.String(), cause)
	}
	tw.Flush()
	return printScopeGate(out, requireScope, code, authorized, reason)
}

type sysClock struct{}

func (sysClock) Now() time.Time { return time.Now() }
