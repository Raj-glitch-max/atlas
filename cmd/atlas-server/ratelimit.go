package main

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// rateLimiter is a zero-dependency, per-client token-bucket limiter for the
// mutating endpoints. It protects /issue, /revoke, /verify, and /session from
// abuse without adding a dependency. A bucket holds up to `burst` tokens and
// refills at `perMinute` tokens per minute.
//
// Buckets are keyed by client IP and swept lazily. A hard cap (maxBuckets) and
// idle TTL (bucketTTL) bound memory. When at cap after sweep, new unseen IPs
// are rejected with 429.
type rateLimiter struct {
	perMinute  int
	burst      int
	clock      Clock
	maxBuckets int           // hard cap on number of buckets (default 10000)
	bucketTTL  time.Duration // idle TTL for buckets (default 15m)

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

const (
	defaultMaxBuckets = 10000
	defaultBucketTTL  = 15 * time.Minute
)

func newRateLimiter(perMinute int, clock Clock) *rateLimiter {
	burst := perMinute / 6 // ~10s worth of headroom
	if burst < 1 {
		burst = 1
	}
	return &rateLimiter{
		perMinute:  perMinute,
		burst:      burst,
		clock:      clock,
		maxBuckets: defaultMaxBuckets,
		bucketTTL:  defaultBucketTTL,
		buckets:    map[string]*bucket{},
	}
}

// allow reports whether a request from key may proceed, consuming one token.
// At maxBuckets after sweeping idle entries, the least-recently-used bucket is
// evicted so legitimate new clients are not locked out by a full table.
func (rl *rateLimiter) allow(key string) bool {
	now := rl.clock.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, ok := rl.buckets[key]
	if !ok {
		// New client: sweep idle buckets, then evict LRU if still at cap.
		if len(rl.buckets) >= rl.maxBuckets {
			rl.sweep(now)
			for len(rl.buckets) >= rl.maxBuckets {
				if !rl.evictOldestLocked() {
					break
				}
			}
		}
		rl.buckets[key] = &bucket{tokens: float64(rl.burst) - 1, last: now}
		if len(rl.buckets) > 4096 {
			rl.sweep(now)
		}
		return true
	}
	// Refill by elapsed time, cap at burst.
	elapsed := now.Sub(b.last).Minutes()
	b.tokens += elapsed * float64(rl.perMinute)
	if b.tokens > float64(rl.burst) {
		b.tokens = float64(rl.burst)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// sweep drops buckets that have fully refilled (idle) or exceeded bucketTTL to bound memory.
func (rl *rateLimiter) sweep(now time.Time) {
	for k, b := range rl.buckets {
		idle := now.Sub(b.last)
		if idle > rl.bucketTTL || idle.Minutes()*float64(rl.perMinute) >= float64(rl.burst) {
			delete(rl.buckets, k)
		}
	}
}

// evictOldestLocked removes the least-recently-used bucket. Caller holds rl.mu.
func (rl *rateLimiter) evictOldestLocked() bool {
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, b := range rl.buckets {
		if first || b.last.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.last
			first = false
		}
	}
	if first {
		return false
	}
	delete(rl.buckets, oldestKey)
	return true
}

// clientIP extracts a best-effort client identity for limiting.
//
// trustProxy MUST be false unless the server actually sits behind a trusted proxy
// (Render, Cloud Run, Fly, CDN) that sets forwarding headers. When enabled,
// CF-Connecting-IP and X-Real-IP are preferred; otherwise X-Forwarded-For is read
// from the right-most valid IP so client-supplied left-most entries cannot spoof
// arbitrary buckets to bypass limits or exhaust maxBuckets.
func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		for _, hdr := range []string{"CF-Connecting-IP", "X-Real-IP"} {
			if raw := strings.TrimSpace(r.Header.Get(hdr)); raw != "" {
				if ip := net.ParseIP(raw); ip != nil {
					return ip.String()
				}
			}
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				if ip := net.ParseIP(strings.TrimSpace(parts[i])); ip != nil {
					return ip.String()
				}
			}
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// limit wraps a handler with the token bucket when limiting is enabled.
func (a *App) limit(h http.HandlerFunc) http.HandlerFunc {
	if a.limiter == nil {
		return h
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.limiter.allow(clientIP(r, a.trustProxy)) {
			a.rateLimited.Add(1)
			w.Header().Set("Retry-After", "1")
			writeErr(w, &apiError{Status: http.StatusTooManyRequests, Message: "rate limit exceeded; slow down"})
			return
		}
		h(w, r)
	}
}
