package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
)

// Exit codes: 0 ok · 1 error · 2 usage · 3 verify produced a non-accept verdict
// (so `atlas verify $rec && …` gates on Accept).
const (
	exitOK      = 0
	exitError   = 1
	exitUsage   = 2
	exitNonPass = 3
)

func cmdIssue(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("issue", flag.ContinueOnError)
	fs.SetOutput(out)
	principal := fs.String("principal", "", "SPIFFE ID delegating authority (required)")
	delegate := fs.String("delegate", "", "SPIFFE ID receiving the delegation (required)")
	scope := fs.String("scope", "", "comma-separated capabilities, e.g. read:orders,write:audit (required)")
	ttl := fs.Int("ttl", 3600, "lifetime in seconds")
	quiet := fs.Bool("q", false, "print only the record (for piping to `atlas verify -`)")
	asJSON := fs.Bool("json", false, "output structured JSON")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *principal == "" || *delegate == "" || *scope == "" {
		fmt.Fprintln(out, "issue: --principal, --delegate and --scope are required")
		return exitUsage
	}
	r, err := c.issue(map[string]any{
		"principal": *principal, "delegate": *delegate,
		"scope": splitScope(*scope), "ttlSeconds": *ttl,
	})
	if err != nil {
		fmt.Fprintln(out, "issue failed:", err)
		return exitError
	}
	if *asJSON {
		return writeJSON(out, r)
	}
	if *quiet {
		fmt.Fprintln(out, r.Record)
		return exitOK
	}
	fmt.Fprintf(out, "issued  %s → %s\n", r.Principal, r.Delegate)
	fmt.Fprintf(out, "scope   %s\n", strings.Join(r.Scope, ", "))
	fmt.Fprintf(out, "expires %s\n", r.ExpiresAt)
	fmt.Fprintf(out, "instance %s\n", r.Instance)
	fmt.Fprintf(out, "\n%s\n", r.Record)
	return exitOK
}

func cmdVerify(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(out)
	offline := fs.Bool("offline", false, "verify locally from a trust bundle — no server, no network")
	bundle := fs.String("bundle", "trust-bundle.json", "trust bundle file (with --offline)")
	maxStale := fs.Duration("max-staleness", 5*time.Minute, "your freshness budget R for the bundled revocation snapshot (with --offline)")
	requireScope := fs.String("require-scope", "", "authorize a specific action: pass only if the capability is valid AND grants this scope (turns verify into an authz gate for a tool adapter)")
	presenterStr := fs.String("presenter", "", "authenticated presenter SPIFFE ID (with --offline and --require-presenter)")
	requirePresenter := fs.Bool("require-presenter", false, "require presenter SPIFFE ID to match record delegate (with --offline)")
	asJSON := fs.Bool("json", false, "output structured JSON")
	quiet := fs.Bool("q", false, "suppress output; rely on exit code (0 accept, 3 reject/inconclusive)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	var presenterID spiffeid.ID
	if *presenterStr != "" {
		id, err := spiffeid.FromString(*presenterStr)
		if err != nil {
			fmt.Fprintln(out, "verify: invalid --presenter SPIFFE ID:", err)
			return exitUsage
		}
		presenterID = id
	}
	rec, err := readRecord(fs.Args())
	if err != nil {
		fmt.Fprintln(out, "verify:", err)
		return exitUsage
	}
	if *offline {
		return verifyOfflineWithOptions(out, *bundle, rec, *maxStale, *requireScope, presenterID, *requirePresenter, *asJSON, *quiet)
	}
	if *requirePresenter || *presenterStr != "" {
		fmt.Fprintln(out, "verify: --presenter and --require-presenter require --offline (online verification derives presenter from mTLS)")
		return exitUsage
	}
	r, err := c.verify(rec)
	if err != nil {
		fmt.Fprintln(out, "verify failed:", err)
		return exitError
	}
	code, authorized, reason := evaluateScopeGate(rec, *requireScope, r.Accept)
	if *asJSON {
		type verifyJSON struct {
			*verifyResp
			Mode          string `json:"mode"`
			RequiredScope string `json:"requiredScope,omitempty"`
			Authorized    *bool  `json:"authorized,omitempty"`
			Reason        string `json:"reason,omitempty"`
		}
		payload := verifyJSON{verifyResp: r, Mode: "online"}
		if *requireScope != "" {
			payload.RequiredScope = *requireScope
			payload.Authorized = &authorized
			if !authorized {
				payload.Reason = reason
			}
		}
		if writeJSON(out, payload) != exitOK {
			return exitError
		}
		return code
	}
	if *quiet {
		return code
	}
	label := strings.ToUpper(r.Decision)
	fmt.Fprintf(out, "%s  (%dµs)", label, r.LatencyMicros)
	if len(r.Causes) > 0 {
		fmt.Fprintf(out, "  %s", strings.Join(r.Causes, ", "))
	}
	fmt.Fprintln(out)
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	for _, e := range r.Trace {
		cause := e.Cause
		if cause == "None" || cause == "" {
			cause = "—"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", e.Check, e.Outcome, cause)
	}
	tw.Flush()
	return printScopeGate(out, *requireScope, code, authorized, reason)
}

// evaluateScopeGate computes the authorization verdict on top of an
// authentication verdict without writing to output.
func evaluateScopeGate(rec, requireScope string, accepted bool) (code int, authorized bool, reason string) {
	if requireScope == "" {
		if !accepted {
			return exitNonPass, false, ""
		}
		return exitOK, true, ""
	}
	if accepted && recordGrantsScope(rec, requireScope) {
		return exitOK, true, ""
	}
	reason = "capability not accepted"
	if accepted {
		reason = fmt.Sprintf("valid, but does not grant %q", requireScope)
	}
	return exitNonPass, false, reason
}

// scopeGate applies the optional --require-scope authorization check on top of
// an authentication verdict. Authorization = the capability is ACCEPTed AND its
// scope grants the requested action. This is the exact decision a tool adapter
// makes before acting with its own credential.
func scopeGate(out io.Writer, rec, requireScope string, accepted bool) int {
	code, authorized, reason := evaluateScopeGate(rec, requireScope, accepted)
	return printScopeGate(out, requireScope, code, authorized, reason)
}

func printScopeGate(out io.Writer, requireScope string, code int, authorized bool, reason string) int {
	if requireScope == "" {
		return code
	}
	if authorized {
		fmt.Fprintf(out, "authorized: YES  (grants %q)\n", requireScope)
		return exitOK
	}
	fmt.Fprintf(out, "authorized: NO   (%s)\n", reason)
	return exitNonPass
}

// recordGrantsScope decodes the record's scope claim (offline, no verify) and
// reports whether it contains the required scope. Only meaningful once the
// record has been authenticated — scopeGate calls it only after ACCEPT.
func recordGrantsScope(rec, required string) bool {
	parts := strings.Split(strings.TrimSpace(rec), ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := b64urlJSON(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		Scope []string `json:"scope"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return false
	}
	for _, s := range claims.Scope {
		if s == required {
			return true
		}
	}
	return false
}

// cmdInspect decodes a record's header and claims locally — no server, offline.
// It does NOT verify the signature; that is what `atlas verify` does.
func cmdInspect(out io.Writer, _ *client, args []string) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(out)
	asJSON := fs.Bool("json", false, "output structured JSON")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	rec, err := readRecord(fs.Args())
	if err != nil {
		fmt.Fprintln(out, "inspect:", err)
		return exitUsage
	}
	parts := strings.Split(strings.TrimSpace(rec), ".")
	if len(parts) != 3 {
		fmt.Fprintln(out, "inspect: not a compact JWS (expected three dot-separated segments)")
		return exitError
	}
	hdr, err := b64urlJSON(parts[0])
	if err != nil {
		fmt.Fprintln(out, "inspect: bad header:", err)
		return exitError
	}
	payload, err := b64urlJSON(parts[1])
	if err != nil {
		fmt.Fprintln(out, "inspect: bad payload:", err)
		return exitError
	}
	if *asJSON {
		return writeJSON(out, map[string]any{
			"header":         json.RawMessage(hdr),
			"claims":         json.RawMessage(payload),
			"signatureBytes": len(parts[2]),
			"verified":       false,
		})
	}
	fmt.Fprintln(out, "header")
	fmt.Fprintln(out, indent(hdr))
	fmt.Fprintln(out, "claims")
	fmt.Fprintln(out, indent(payload))
	fmt.Fprintf(out, "signature  %d bytes (base64url) — decoded, NOT verified; use `atlas verify` to check\n", len(parts[2]))
	return exitOK
}

func b64urlJSON(seg string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("segment is not a JSON object")
	}
	return raw, nil
}

func indent(raw []byte) string {
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "  ", "  "); err != nil {
		return "  " + string(raw)
	}
	return "  " + buf.String()
}

func cmdRevoke(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("revoke", flag.ContinueOnError)
	fs.SetOutput(out)
	asJSON := fs.Bool("json", false, "output structured JSON")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(out, "usage: atlas revoke [--json] <instance>")
		return exitUsage
	}
	inst := fs.Arg(0)
	if err := c.revoke(inst); err != nil {
		fmt.Fprintln(out, "revoke failed:", err)
		return exitError
	}
	if *asJSON {
		return writeJSON(out, map[string]any{"revoked": true, "instance": inst})
	}
	fmt.Fprintf(out, "revoked %s\n", inst)
	return exitOK
}

func cmdDelegations(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("delegations", flag.ContinueOnError)
	fs.SetOutput(out)
	asJSON := fs.Bool("json", false, "output structured JSON")
	onlyActive := fs.Bool("active", false, "show only non-revoked delegations")
	onlyRevoked := fs.Bool("revoked", false, "show only revoked delegations")
	principalFilter := fs.String("principal", "", "filter by principal SPIFFE ID substring")
	delegateFilter := fs.String("delegate", "", "filter by delegate SPIFFE ID substring")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *onlyActive && *onlyRevoked {
		fmt.Fprintln(out, "delegations: --active and --revoked are mutually exclusive")
		return exitUsage
	}
	ds, err := c.delegations()
	if err != nil {
		fmt.Fprintln(out, "delegations failed:", err)
		return exitError
	}
	filtered := make([]delegation, 0, len(ds))
	for _, d := range ds {
		if *onlyActive && d.Revoked {
			continue
		}
		if *onlyRevoked && !d.Revoked {
			continue
		}
		if *principalFilter != "" && !strings.Contains(d.Principal, *principalFilter) {
			continue
		}
		if *delegateFilter != "" && !strings.Contains(d.Delegate, *delegateFilter) {
			continue
		}
		filtered = append(filtered, d)
	}
	if *asJSON {
		return writeJSON(out, map[string]any{"delegations": filtered})
	}
	if len(filtered) == 0 {
		fmt.Fprintln(out, "no delegations issued yet")
		return exitOK
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "INSTANCE\tPRINCIPAL\tDELEGATE\tSCOPE\tSTATUS")
	for _, d := range filtered {
		status := "active"
		if d.Revoked {
			status = "revoked"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", short(d.Instance), leaf(d.Principal), leaf(d.Delegate), strings.Join(d.Scope, ","), status)
	}
	tw.Flush()
	return exitOK
}

func cmdGraph(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	fs.SetOutput(out)
	asJSON := fs.Bool("json", false, "output structured JSON")
	asDOT := fs.Bool("dot", false, "output Graphviz DOT format")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *asJSON && *asDOT {
		fmt.Fprintln(out, "graph: --json and --dot are mutually exclusive")
		return exitUsage
	}
	g, err := c.graph()
	if err != nil {
		fmt.Fprintln(out, "graph failed:", err)
		return exitError
	}
	if *asJSON {
		return writeJSON(out, g)
	}
	if *asDOT {
		fmt.Fprintln(out, "digraph atlas_delegations {")
		fmt.Fprintln(out, "  rankdir=LR;")
		for _, e := range g.Edges {
			style := "solid"
			color := "#0ea5e9"
			if e.Revoked {
				style = "dashed"
				color = "#e11d48"
			}
			fmt.Fprintf(out, "  %q -> %q [label=%q, style=%s, color=%q];\n",
				e.From, e.To, strings.Join(e.Scope, ","), style, color)
		}
		fmt.Fprintln(out, "}")
		return exitOK
	}
	if len(g.Edges) == 0 {
		fmt.Fprintln(out, "empty graph")
		return exitOK
	}
	for _, e := range g.Edges {
		arrow := "──►"
		if e.Revoked {
			arrow = "──✗"
		}
		fmt.Fprintf(out, "%s %s %s  [%s]\n", leaf(e.From), arrow, leaf(e.To), strings.Join(e.Scope, ","))
	}
	fmt.Fprintf(out, "\n%d identities · %d delegations\n", len(g.Nodes), len(g.Edges))
	return exitOK
}

func cmdAudit(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(out)
	limit := fs.Int("limit", 50, "max events")
	eventType := fs.String("type", "", "filter by event type (issue | issue.refused | verify | revoke)")
	asJSON := fs.Bool("json", false, "output structured JSON")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	a, err := c.audit(*limit)
	if err != nil {
		fmt.Fprintln(out, "audit failed:", err)
		return exitError
	}
	events := a.Events
	if *eventType != "" {
		filtered := events[:0]
		for _, e := range events {
			if e.Type == *eventType {
				filtered = append(filtered, e)
			}
		}
		events = filtered
	}
	if *asJSON {
		return writeJSON(out, map[string]any{"events": events})
	}
	if len(events) == 0 {
		fmt.Fprintln(out, "no matching audit events")
		return exitOK
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	for _, e := range events {
		detail := e.Decision
		if detail == "" {
			detail = e.Detail
		}
		subject := leaf(e.Delegate)
		if subject == "" {
			subject = short(e.Instance)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.Time, e.Type, subject, detail)
	}
	tw.Flush()
	return exitOK
}

func cmdDoctor(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(out)
	asJSON := fs.Bool("json", false, "output structured JSON")
	bundlePath := fs.String("bundle", "", "optional trust bundle path to validate offline")
	maxStale := fs.Duration("max-staleness", 5*time.Minute, "freshness budget R when validating --bundle")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	report := map[string]any{"api": c.base}
	ok := true

	if *bundlePath != "" {
		bReport := map[string]any{"path": *bundlePath}
		lb, err := loadAndValidateBundle(*bundlePath)
		if err != nil {
			ok = false
			bReport["valid"] = false
			bReport["error"] = err.Error()
		} else {
			age := time.Since(lb.file.Revocation.AsOf)
			fresh := age <= *maxStale
			if !fresh {
				ok = false
			}
			bReport["valid"] = true
			bReport["trustDomain"] = lb.file.TrustDomain
			bReport["keys"] = len(lb.file.Keys)
			bReport["revoked"] = len(lb.file.Revocation.Revoked)
			bReport["snapshotAgeMs"] = age.Milliseconds()
			bReport["maxStalenessMs"] = maxStale.Milliseconds()
			bReport["fresh"] = fresh
		}
		report["bundle"] = bReport
	} else {
		if err := c.health(); err != nil {
			ok = false
			report["reachable"] = false
			report["error"] = err.Error()
		} else {
			report["reachable"] = true
			if v, err := c.version(); err == nil {
				report["version"] = v
			}
		}
	}

	if *asJSON {
		report["ok"] = ok
		if writeJSON(out, report) != exitOK {
			return exitError
		}
		if !ok {
			return exitError
		}
		return exitOK
	}

	fmt.Fprintf(out, "atlas doctor\n  api: %s\n", c.base)
	if *bundlePath != "" {
		bRep := report["bundle"].(map[string]any)
		if bRep["valid"] != true {
			fmt.Fprintf(out, "  bundle: INVALID (%s)\n", bRep["error"])
			return exitError
		}
		fmt.Fprintf(out, "  bundle: valid ✓ (%s, %d key(s), %d revoked)\n",
			bRep["trustDomain"], bRep["keys"], bRep["revoked"])
		fmt.Fprintf(out, "  snapshot age: %dms / budget %s (fresh=%v)\n",
			bRep["snapshotAgeMs"], *maxStale, bRep["fresh"])
		if !ok {
			return exitError
		}
		return exitOK
	}
	if !ok {
		fmt.Fprintf(out, "  server: UNREACHABLE (%s)\n", report["error"])
		fmt.Fprintln(out, "\n  → start it with:  go run ./cmd/atlas-server")
		return exitError
	}
	fmt.Fprintln(out, "  server: reachable ✓")
	if v, has := report["version"].(map[string]any); has {
		fmt.Fprintf(out, "  trust domain: %v\n  algorithm: %v\n  revocation R: %v\n", v["trustDomain"], v["algorithm"], v["revocationR"])
	}
	return exitOK
}

func cmdVersion(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(out)
	asJSON := fs.Bool("json", false, "output structured JSON")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	v, err := c.version()
	if *asJSON {
		payload := map[string]any{"clientVersion": cliVersion}
		if err == nil {
			payload["server"] = v
		}
		return writeJSON(out, payload)
	}
	fmt.Fprintf(out, "atlas %s\n", cliVersion)
	if err == nil {
		fmt.Fprintf(out, "server %v (%v)\n", v["version"], v["trustDomain"])
	}
	return exitOK
}

func cmdStats(out io.Writer, c *client, args []string) int {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	fs.SetOutput(out)
	asJSON := fs.Bool("json", false, "output structured JSON")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	s, err := c.stats()
	if err != nil {
		fmt.Fprintln(out, "stats failed:", err)
		return exitError
	}
	if *asJSON {
		return writeJSON(out, s)
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintf(tw, "trust domain\t%v\n", s["trustDomain"])
	fmt.Fprintf(tw, "delegations\t%v\n", s["delegations"])
	fmt.Fprintf(tw, "issued\t%v\n", s["issued"])
	fmt.Fprintf(tw, "verified\t%v (accept=%v reject=%v inconclusive=%v)\n",
		s["verified"], s["accept"], s["reject"], s["inconclusive"])
	fmt.Fprintf(tw, "revoked\t%v\n", s["revoked"])
	fmt.Fprintf(tw, "snapshot age\t%vs (R=%v)\n", s["snapshotAgeSecond"], s["revocationR"])
	tw.Flush()
	return exitOK
}

// ---- helpers ----

func splitScope(s string) []string {
	parts := strings.Split(s, ",")
	out := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// readRecord returns the record from the first arg, or stdin when the arg is
// "-" (so `atlas issue -q … | atlas verify -` works).
func readRecord(args []string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("usage: atlas verify <record|->")
	}
	if args[0] == "-" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	return args[0], nil
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12] + "…"
	}
	return s
}

// leaf trims a SPIFFE ID to its trailing path segment for compact display.
func leaf(id string) string {
	if id == "" {
		return ""
	}
	if i := strings.LastIndex(id, "/"); i >= 0 && i < len(id)-1 {
		return id[i+1:]
	}
	return id
}
