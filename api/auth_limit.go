package api

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

const (
	authAttemptWindow  = 15 * time.Minute
	authAttemptsPerKey = 10
	authAttemptsGlobal = 300
	globalAttemptKey   = "*"
	maxTrustedClients  = 64
)

// attemptLimiter caps password attempts per key in fixed windows. A key over
// its cap is refused until its window ends, so a lockout never outlasts
// authAttemptWindow. A client that gave the right password recently is
// trusted: it skips the global cap, so a flood from elsewhere cannot keep
// the operator out, but its own per-client cap still applies.
type attemptLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	windows map[string]attemptWindow
	trusted map[string]time.Time
	// perKey and global are the caps, those for passwords when zero.
	perKey, global int
}

type attemptWindow struct {
	start    time.Time
	attempts int
}

func (l *attemptLimiter) limit(key string) int {
	if key == globalAttemptKey {
		return cmp.Or(l.global, authAttemptsGlobal)
	}
	return cmp.Or(l.perKey, authAttemptsPerKey)
}

// tick returns the time and drops expired windows and trust. The caller holds mu.
func (l *attemptLimiter) tick() time.Time {
	now := time.Now()
	if l.now != nil {
		now = l.now()
	}
	if l.windows == nil {
		l.windows = map[string]attemptWindow{}
		l.trusted = map[string]time.Time{}
	}
	maps.DeleteFunc(l.windows, func(_ string, w attemptWindow) bool { return now.Sub(w.start) >= authAttemptWindow })
	maps.DeleteFunc(l.trusted, func(_ string, at time.Time) bool { return now.Sub(at) >= sessionMaxLifetime })
	return now
}

// take counts an attempt by client against client, the global key and any
// other keys, or returns how long until all of them allow one and counts
// nothing.
func (l *attemptLimiter) take(client string, others ...string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.tick()
	_, trusted := l.trusted[client]
	keys := append([]string{client, globalAttemptKey}, others...)
	var wait time.Duration
	for _, k := range keys {
		if k == globalAttemptKey && trusted {
			continue
		}
		if w, ok := l.windows[k]; ok && w.attempts >= l.limit(k) {
			wait = max(wait, w.start.Add(authAttemptWindow).Sub(now))
		}
	}
	if wait > 0 {
		return wait
	}
	for _, k := range keys {
		w, ok := l.windows[k]
		if !ok {
			w.start = now
		}
		w.attempts++
		l.windows[k] = w
	}
	return 0
}

// refund takes back an attempt that gave the right password, so only failed
// attempts count toward a lockout, and trusts its client.
func (l *attemptLimiter) refund(client string, others ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.tick()
	for _, k := range append([]string{client, globalAttemptKey}, others...) {
		if w, ok := l.windows[k]; ok && w.attempts > 0 {
			w.attempts--
			l.windows[k] = w
		}
	}
	l.trusted[client] = now
	if len(l.trusted) > maxTrustedClients {
		oldest := client
		for k, at := range l.trusted {
			if at.Before(l.trusted[oldest]) {
				oldest = k
			}
		}
		delete(l.trusted, oldest)
	}
}

// clientAttemptKey names the connection's address, never X-Forwarded-For, which
// a client can set. IPv6 clients are grouped by /64, the smallest block one
// usually gets. Behind a reverse proxy every client shares the proxy's address.
func clientAttemptKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return "ip:" + host
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() {
		p, _ := ip.Prefix(64)
		return "ip:" + p.String()
	}
	return "ip:" + ip.String()
}

func writeTooManyAttempts(w http.ResponseWriter, wait time.Duration) {
	secs := int(math.Ceil(wait.Seconds()))
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeError(w, http.StatusTooManyRequests, fmt.Sprintf("too many failed password attempts, try again in %d seconds", secs))
}
