package atlas

import "time"

// Delegation is the metadata view of an issued delegation.
type Delegation struct {
	Instance  string    `json:"instance"`
	Principal string    `json:"principal"`
	Delegate  string    `json:"delegate"`
	Scope     []string  `json:"scope"`
	IssuedAt  time.Time `json:"issuedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	Revoked   bool      `json:"revoked"`
}

// TrustBundle is the relying-party trust bundle exported by GET /bundle.
type TrustBundle struct {
	Version     int               `json:"version"`
	TrustDomain string            `json:"trustDomain"`
	Keys        map[string]string `json:"keys"`
	Revocation  BundleRevocation  `json:"revocation"`
	ExportedAt  time.Time         `json:"exportedAt"`
}

// BundleRevocation is the signed revocation snapshot inside a TrustBundle.
type BundleRevocation struct {
	ListID  string    `json:"listId"`
	AsOf    time.Time `json:"asOf"`
	Revoked []string  `json:"revoked"`
	Sig     string    `json:"sig"`
}

// StatsSummary is the typed response from GET /stats.
type StatsSummary struct {
	Issued            int64   `json:"issued"`
	Revoked           int64   `json:"revoked"`
	Verified          int64   `json:"verified"`
	Accept            int64   `json:"accept"`
	Reject            int64   `json:"reject"`
	Inconclusive      int64   `json:"inconclusive"`
	Delegations       int     `json:"delegations"`
	SnapshotAgeSecond float64 `json:"snapshotAgeSecond"`
	TrustDomain       string  `json:"trustDomain"`
	RevocationR       string  `json:"revocationR"`
}

// ActivitySummary is the anonymized cross-session aggregate from GET /activity.
type ActivitySummary struct {
	IssuedToday         int64     `json:"issuedToday"`
	VerifiedToday       int64     `json:"verifiedToday"`
	RevokedToday        int64     `json:"revokedToday"`
	IssuedLastHour      int64     `json:"issuedLastHour"`
	VerifiedLastHour    int64     `json:"verifiedLastHour"`
	RevocationsLastHour int64     `json:"revocationsLastHour"`
	LiveSessions        int       `json:"liveSessions"`
	TrustDomain         string    `json:"trustDomain"`
	AsOf                time.Time `json:"asOf"`
}

// SessionInfo is returned by POST /session.
type SessionInfo struct {
	Session       string `json:"session"`
	Header        string `json:"header"`
	IdleTTLSecond int    `json:"idleTTLSecond"`
	Note          string `json:"note"`
}
