package api

import (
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
)

// attemptLimiter caps password attempts per key in fixed windows. A key over
// its cap is refused until its window ends, so a lockout never outlasts
// authAttemptWindow.
type attemptLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	windows map[string]attemptWindow
}

type attemptWindow struct {
	start    time.Time
	attempts int
}

func attemptLimit(key string) int {
	if key == globalAttemptKey {
		return authAttemptsGlobal
	}
	return authAttemptsPerKey
}

// take counts an attempt against every key, or returns how long until all of
// them allow one and counts nothing.
func (l *attemptLimiter) take(keys ...string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.now != nil {
		now = l.now()
	}
	if l.windows == nil {
		l.windows = map[string]attemptWindow{}
	}
	maps.DeleteFunc(l.windows, func(_ string, w attemptWindow) bool { return now.Sub(w.start) >= authAttemptWindow })
	var wait time.Duration
	for _, k := range keys {
		if w, ok := l.windows[k]; ok && w.attempts >= attemptLimit(k) {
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
// attempts count toward a lockout.
func (l *attemptLimiter) refund(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if w, ok := l.windows[k]; ok && w.attempts > 0 {
			w.attempts--
			l.windows[k] = w
		}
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
