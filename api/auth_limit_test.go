package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func authFrom(h http.Handler, remote, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Host = "localhost:9400"
	r.RemoteAddr = remote
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func limitedAPI(t *testing.T) (*API, http.Handler, *time.Time) {
	t.Helper()
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	now := time.Now()
	a.authAttempts.now = func() time.Time { return now }
	h := a.Handler()
	if w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse")); w.Code != 200 {
		t.Fatalf("init: %d", w.Code)
	}
	return a, h, &now
}

func assertRetryAfter(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("want 429, got %d %s", w.Code, w.Body)
	}
	secs, err := strconv.Atoi(w.Header().Get("Retry-After"))
	if err != nil || secs <= 0 || secs > int(authAttemptWindow.Seconds()) {
		t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
	}
}

func TestLoginRateLimit(t *testing.T) {
	_, h, now := limitedAPI(t)
	const attacker, other = "198.51.100.7:4000", "203.0.113.9:5000"

	for i := range authAttemptsPerKey {
		if w := authFrom(h, attacker, "/api/auth/login", `{"password":"wrong password"}`); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	assertRetryAfter(t, authFrom(h, attacker, "/api/auth/login", `{"password":"wrong password"}`))
	assertRetryAfter(t, authFrom(h, "198.51.100.7:4001", "/api/auth/login", `{"password":"correct horse"}`))

	if w := authFrom(h, other, "/api/auth/login", `{"password":"correct horse"}`); w.Code != http.StatusOK {
		t.Fatalf("other client: %d", w.Code)
	}

	*now = now.Add(authAttemptWindow)
	if w := authFrom(h, attacker, "/api/auth/login", `{"password":"correct horse"}`); w.Code != http.StatusOK {
		t.Fatalf("after the window: %d %s", w.Code, w.Body)
	}
}

func TestLoginRateLimitCountsOnlyFailures(t *testing.T) {
	_, h, _ := limitedAPI(t)
	for i := range 2 * authAttemptsPerKey {
		if w := authFrom(h, "198.51.100.7:4000", "/api/auth/login", `{"password":"correct horse"}`); w.Code != http.StatusOK {
			t.Fatalf("login %d: %d", i, w.Code)
		}
	}
}

func TestLoginRateLimitIPv6Prefix(t *testing.T) {
	_, h, _ := limitedAPI(t)
	for i := range authAttemptsPerKey {
		remote := "[2001:db8::" + strconv.Itoa(i+1) + "]:4000"
		if w := authFrom(h, remote, "/api/auth/login", `{"password":"wrong password"}`); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	assertRetryAfter(t, authFrom(h, "[2001:db8::ffff]:4000", "/api/auth/login", `{"password":"wrong password"}`))
}

func TestChangePasswordRateLimit(t *testing.T) {
	_, h, now := limitedAPI(t)
	session := loginCookie(t, h, "correct horse")
	wrong := `{"current_password":"wrong password","new_password":"battery staple"}`
	right := `{"current_password":"correct horse","new_password":"battery staple"}`

	for i := range authAttemptsPerKey {
		remote := "198.51.100." + strconv.Itoa(i+1) + ":4000"
		if w := authFrom(h, remote, "/api/auth/change-password", wrong, session); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	assertRetryAfter(t, authFrom(h, "203.0.113.9:5000", "/api/auth/change-password", right, session))

	*now = now.Add(authAttemptWindow)
	if w := authFrom(h, "203.0.113.9:5000", "/api/auth/change-password", right, session); w.Code != http.StatusOK {
		t.Fatalf("after the window: %d %s", w.Code, w.Body)
	}
}

func TestAttemptLimiterGlobalCap(t *testing.T) {
	now := time.Now()
	l := attemptLimiter{now: func() time.Time { return now }}
	for i := range authAttemptsGlobal {
		if wait := l.take("ip:" + strconv.Itoa(i)); wait != 0 {
			t.Fatalf("attempt %d refused", i)
		}
	}
	if wait := l.take("ip:fresh"); wait <= 0 || wait > authAttemptWindow {
		t.Fatalf("global cap not applied: %v", wait)
	}
	if _, counted := l.windows["ip:fresh"]; counted {
		t.Fatal("refused attempt was counted")
	}
	now = now.Add(authAttemptWindow)
	if wait := l.take("ip:fresh"); wait != 0 {
		t.Fatalf("global cap after the window: %v", wait)
	}
}

func TestAttemptLimiterTrustedClientSkipsGlobalCap(t *testing.T) {
	now := time.Now()
	l := attemptLimiter{now: func() time.Time { return now }}
	const operator = "ip:operator"
	if wait := l.take(operator); wait != 0 {
		t.Fatalf("first attempt: %v", wait)
	}
	l.refund(operator)
	flood := func() {
		t.Helper()
		for i := range authAttemptsGlobal {
			if wait := l.take("ip:" + strconv.Itoa(i)); wait != 0 {
				t.Fatalf("flood attempt %d refused", i)
			}
		}
	}
	flood()
	if wait := l.take("ip:stranger"); wait == 0 {
		t.Fatal("untrusted client passed the global cap")
	}
	if wait := l.take(operator); wait != 0 {
		t.Fatalf("trusted client held by the global cap: %v", wait)
	}
	if got := l.windows[globalAttemptKey].attempts; got != authAttemptsGlobal+1 {
		t.Fatalf("trusted attempt not counted globally: %d", got)
	}
	for i := 1; i < authAttemptsPerKey; i++ {
		if wait := l.take(operator); wait != 0 {
			t.Fatalf("trusted attempt %d refused", i)
		}
	}
	if wait := l.take(operator); wait == 0 {
		t.Fatal("trusted client passed its own cap")
	}

	now = now.Add(sessionMaxLifetime)
	flood()
	if wait := l.take(operator); wait == 0 {
		t.Fatal("trust outlived sessionMaxLifetime")
	}
}

func TestAttemptLimiterTrustedBound(t *testing.T) {
	now := time.Now()
	l := attemptLimiter{now: func() time.Time { return now }}
	for i := range maxTrustedClients + 10 {
		now = now.Add(time.Second)
		l.refund("ip:" + strconv.Itoa(i))
	}
	if len(l.trusted) != maxTrustedClients {
		t.Fatalf("trusted: %d, want %d", len(l.trusted), maxTrustedClients)
	}
	if _, ok := l.trusted["ip:0"]; ok {
		t.Fatal("oldest trusted client kept")
	}
	if _, ok := l.trusted["ip:"+strconv.Itoa(maxTrustedClients+9)]; !ok {
		t.Fatal("newest trusted client dropped")
	}
}
