package vectors_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Raj-glitch-max/atlas/internal/issuance"
	"github.com/Raj-glitch-max/atlas/internal/record"
	"github.com/Raj-glitch-max/atlas/internal/revstatus"
	"github.com/Raj-glitch-max/atlas/internal/truststore"
	"github.com/Raj-glitch-max/atlas/internal/verify"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
)

const presenterVectorsPath = "presenter-vectors.json"

type presenterVectorFile struct {
	Vectors []presenterVector `json:"vectors"`
}

type presenterVector struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Policy      struct {
		R                string `json:"R"`
		SkewTolerance    string `json:"skewTolerance"`
		RequirePresenter bool   `json:"requirePresenter"`
	} `json:"policy"`
	Record struct {
		Principal   string   `json:"principal"`
		Delegate    string   `json:"delegate"`
		Scope       []string `json:"scope"`
		IssuedAt    string   `json:"issuedAt"`
		Expiration  string   `json:"expiration"`
		IssuerKeyID string   `json:"issuerKeyId"`
	} `json:"record"`
	Presenter string   `json:"presenter"`
	Expect    string   `json:"expect"`
	Causes    []string `json:"causes"`
	Trace     struct {
		Checks []struct {
			Name    string `json:"name"`
			Outcome string `json:"outcome"`
			Cause   string `json:"cause"`
			Detail  string `json:"detail"`
		} `json:"checks"`
	} `json:"trace"`
}

type presenterRevAdapter struct{ p revstatus.Provider }

func (a presenterRevAdapter) StatusOf(id record.InstanceID) verify.RevocationStatus {
	ans := a.p.StatusOf(id)
	st := verify.Indeterminate
	switch ans.State {
	case revstatus.NotObservedRevoked:
		st = verify.NotObservedRevoked
	case revstatus.ObservablyRevoked:
		st = verify.ObservablyRevoked
	}
	return verify.RevocationStatus{State: st, AsOf: ans.AsOf}
}

func TestPresenterVectorsReplay(t *testing.T) {
	raw, err := os.ReadFile(presenterVectorsPath)
	if err != nil {
		t.Fatalf("read %s: %v", presenterVectorsPath, err)
	}
	var vf presenterVectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatalf("parse %s: %v", presenterVectorsPath, err)
	}
	if len(vf.Vectors) == 0 {
		t.Fatalf("%s contains zero vectors", presenterVectorsPath)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	for _, vec := range vf.Vectors {
		vec := vec
		t.Run(vec.Name, func(t *testing.T) {
			principal := spiffeid.RequireFromString(vec.Record.Principal)
			delegate := spiffeid.RequireFromString(vec.Record.Delegate)
			issuedAt := parseTime(t, vec.Record.IssuedAt)
			expiration := parseTime(t, vec.Record.Expiration)

			// Pick a verification instant cleanly inside [issuedAt, expiration].
			now := issuedAt.Add(24 * time.Hour).Truncate(time.Millisecond)
			if !now.Before(expiration) {
				now = issuedAt.Add(expiration.Sub(issuedAt) / 2).Truncate(time.Millisecond)
			}

			inst, err := issuance.RandomMinter{}.Mint()
			if err != nil {
				t.Fatal(err)
			}
			rec, err := record.Seal(record.Assertions{
				Principal:  principal,
				Delegate:   delegate,
				Scope:      vec.Record.Scope,
				IssuedAt:   issuedAt,
				Expiration: expiration,
				Instance:   inst,
			}, record.Signer{Key: key, KeyID: vec.Record.IssuerKeyID})
			if err != nil {
				t.Fatalf("seal: %v", err)
			}

			tm, err := record.NewTrustMaterial(principal.TrustDomain(), map[string]*ecdsa.PublicKey{
				vec.Record.IssuerKeyID: &key.PublicKey,
			})
			if err != nil {
				t.Fatal(err)
			}
			trust := truststore.New()
			if err := trust.Provision(tm, now); err != nil {
				t.Fatal(err)
			}

			listID := "presenter-test-list"
			pub, err := revstatus.NewPublisher(key, listID)
			if err != nil {
				t.Fatal(err)
			}
			snap, err := pub.Publish(nil, now)
			if err != nil {
				t.Fatal(err)
			}
			prov := revstatus.NewSignedSetProvider(&key.PublicKey, listID)
			if _, err := prov.Ingest(snap); err != nil {
				t.Fatal(err)
			}

			rDur, err := time.ParseDuration(vec.Policy.R)
			if err != nil {
				t.Fatalf("parse R: %v", err)
			}
			skewDur, err := time.ParseDuration(vec.Policy.SkewTolerance)
			if err != nil {
				t.Fatalf("parse skewTolerance: %v", err)
			}
			policy, err := verify.NewPolicy(rDur, skewDur, vec.Policy.RequirePresenter)
			if err != nil {
				t.Fatalf("policy: %v", err)
			}
			verifier, err := verify.NewVerifier(policy, trust, presenterRevAdapter{p: prov}, clockPort{now})
			if err != nil {
				t.Fatalf("verifier: %v", err)
			}

			var presenter spiffeid.ID
			if vec.Presenter != "" {
				presenter = spiffeid.RequireFromString(vec.Presenter)
			}

			verdict, trace := verifier.Verify(rec.Presented(), presenter)

			wantDec := "Reject"
			switch verdict.Decision {
			case verify.Accept:
				wantDec = "Accept"
			case verify.InconclusiveRejected:
				wantDec = "Inconclusive"
			}
			if wantDec != vec.Expect {
				t.Fatalf("decision = %s, vector expects %s (causes=%v)", wantDec, vec.Expect, causeNames(verdict.Causes))
			}
			if !sameSet(causeNames(verdict.Causes), vec.Causes) {
				t.Fatalf("causes = %v, vector expects %v", causeNames(verdict.Causes), vec.Causes)
			}

			if len(trace.Entries) != len(vec.Trace.Checks) {
				t.Fatalf("trace length = %d, vector expects %d", len(trace.Entries), len(vec.Trace.Checks))
			}
			for i, wantChk := range vec.Trace.Checks {
				gotChk := trace.Entries[i]
				if string(gotChk.Check) != wantChk.Name {
					t.Errorf("check[%d].name = %q, want %q", i, gotChk.Check, wantChk.Name)
				}
				if gotChk.Outcome.String() != wantChk.Outcome {
					t.Errorf("check[%d].outcome = %q, want %q", i, gotChk.Outcome.String(), wantChk.Outcome)
				}
				if wantChk.Cause != "" && gotChk.Cause.String() != wantChk.Cause {
					t.Errorf("check[%d].cause = %q, want %q", i, gotChk.Cause.String(), wantChk.Cause)
				}
				if wantChk.Detail != "" && gotChk.Detail != wantChk.Detail {
					t.Errorf("check[%d].detail = %q, want %q", i, gotChk.Detail, wantChk.Detail)
				}
			}
		})
	}
}
