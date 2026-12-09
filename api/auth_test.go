package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func authDo(h http.Handler, method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "localhost:9400"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func initBody(t *testing.T, a *API, password string) string {
	t.Helper()
	token, err := a.IssueSetupToken()
	if err != nil || token == "" {
		t.Fatalf("setup token %q: %v", token, err)
	}
	return `{"password":"` + password + `","setup_token":"` + token + `"}`
}

func sessionFrom(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func TestAuthFlow(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	h := a.Handler()

	if w := authDo(h, "GET", "/api/engagement", ""); w.Code != 401 {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
	if w := authDo(h, "POST", "/api/auth/init", `{"password":"short"}`); w.Code != 400 {
		t.Fatalf("short password: %d", w.Code)
	}
	w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse"))
	if w.Code != 200 {
		t.Fatalf("init: %d", w.Code)
	}
	cookie := sessionFrom(t, w)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie flags: %+v", cookie)
	}
	if w := authDo(h, "POST", "/api/auth/init", `{"password":"another one"}`); w.Code != 409 {
		t.Fatalf("re-init: %d", w.Code)
	}
	if w := authDo(h, "POST", "/api/auth/login", `{"password":"wrong password"}`); w.Code != 401 {
		t.Fatalf("bad login: %d", w.Code)
	}
	if w := authDo(h, "POST", "/api/auth/login", `{"password":"correct horse"}`); w.Code != 200 {
		t.Fatalf("login: %d", w.Code)
	}
	if w := authDo(h, "GET", "/api/auth/status", ""); !strings.Contains(w.Body.String(), `"initialized":true`) {
		t.Fatalf("status: %s", w.Body.String())
	}

	tampered := &http.Cookie{Name: sessionCookie, Value: cookie.Value[:len(cookie.Value)-1] + "x"}
	if w := authDo(h, "POST", "/api/auth/change-password", `{"current_password":"correct horse","new_password":"battery staple"}`, tampered); w.Code != 401 {
		t.Fatalf("tampered cookie: %d", w.Code)
	}
	if w := authDo(h, "POST", "/api/auth/change-password", `{"current_password":"nope nope","new_password":"battery staple"}`, cookie); w.Code != 401 {
		t.Fatalf("wrong current: %d", w.Code)
	}
	if w := authDo(h, "POST", "/api/auth/change-password", `{"current_password":"correct horse","new_password":"battery staple"}`, cookie); w.Code != 200 {
		t.Fatalf("change: %d", w.Code)
	}
	if w := authDo(h, "POST", "/api/auth/login", `{"password":"battery staple"}`); w.Code != 200 {
		t.Fatalf("login new: %d", w.Code)
	}
}

func TestAuthNotRequiredPassesThrough(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()))
	w := authDo(a.Handler(), "GET", "/api/auth/status", "")
	if !strings.Contains(w.Body.String(), `"auth_required":false`) {
		t.Fatalf("status: %s", w.Body.String())
	}
}

func TestAuthLogout(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	h := a.Handler()

	w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse"))
	if w.Code != 200 {
		t.Fatalf("init: %d", w.Code)
	}
	cookie := sessionFrom(t, w)

	w = authDo(h, "POST", "/api/auth/logout", "", cookie)
	if w.Code != 200 {
		t.Fatalf("logout: %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("body: %s", w.Body.String())
	}
	var cleared *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie {
			cleared = c
		}
	}
	if cleared == nil || cleared.MaxAge != -1 || cleared.Value != "" {
		t.Fatalf("session cookie not cleared: %+v", cleared)
	}
}

func TestAuthLogout_NoAuth(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()))
	h := a.Handler()
	w := authDo(h, "POST", "/api/auth/logout", "")
	if w.Code != 200 {
		t.Fatalf("logout without auth: %d", w.Code)
	}
}

func TestAuthChangePassword_ShortNew(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	h := a.Handler()
	w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse"))
	cookie := sessionFrom(t, w)
	w = authDo(h, "POST", "/api/auth/change-password", `{"current_password":"correct horse","new_password":"short"}`, cookie)
	if w.Code != 400 {
		t.Fatalf("short new password: %d", w.Code)
	}
}

func TestAuthChangePassword_BadBody(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	h := a.Handler()
	w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse"))
	cookie := sessionFrom(t, w)
	w = authDo(h, "POST", "/api/auth/change-password", "{invalid", cookie)
	if w.Code != 400 {
		t.Fatalf("bad body: %d", w.Code)
	}
}

func TestAuthChangePassword_NotInitialized(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()))
	h := a.Handler()
	w := authDo(h, "POST", "/api/auth/change-password", `{"current_password":"x","new_password":"longpassword"}`)
	if w.Code != 409 {
		t.Fatalf("not initialized: %d", w.Code)
	}
}

func TestAuthLogin_BadBody(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()))
	h := a.Handler()
	w := authDo(h, "POST", "/api/auth/login", "{invalid")
	if w.Code != 400 {
		t.Fatalf("bad body: %d", w.Code)
	}
}

func TestAuthLogin_NotInitialized(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()))
	h := a.Handler()
	w := authDo(h, "POST", "/api/auth/login", `{"password":"anything"}`)
	if w.Code != 409 {
		t.Fatalf("not initialized: %d", w.Code)
	}
}

func TestAuthInitSetupToken(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	h := a.Handler()
	if w := authDo(h, "POST", "/api/auth/init", `{"password":"correct horse"}`); w.Code != http.StatusForbidden {
		t.Fatalf("no token issued: %d", w.Code)
	}
	token, err := a.IssueSetupToken()
	if err != nil || len(token) != 32 {
		t.Fatalf("token %q: %v", token, err)
	}
	for _, body := range []string{
		`{"password":"correct horse"}`,
		`{"password":"correct horse","setup_token":""}`,
		`{"password":"correct horse","setup_token":"` + strings.Repeat("0", 32) + `"}`,
		`{"password":"correct horse","setup_token":"` + token[:31] + `"}`,
	} {
		if w := authDo(h, "POST", "/api/auth/init", body); w.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", body, w.Code)
		}
	}
	if w := authDo(h, "GET", "/api/auth/status", ""); !strings.Contains(w.Body.String(), `"initialized":false`) {
		t.Fatalf("status: %s", w.Body.String())
	}

	r := httptest.NewRequest("POST", "/api/auth/init", strings.NewReader(`{"password":"correct horse","setup_token":"`+token+`"}`))
	r.Host = "artex.example:9400"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("right token from a remote Host: %d %s", w.Code, w.Body)
	}
	if a.setupToken != "" {
		t.Fatal("setup token still active after init")
	}
	if tok, err := a.IssueSetupToken(); err != nil || tok != "" {
		t.Fatalf("token issued after init: %q %v", tok, err)
	}

	if err := a.files.Delete(authFile); err != nil {
		t.Fatal(err)
	}
	if w := authDo(h, "POST", "/api/auth/init", `{"password":"another one","setup_token":"`+token+`"}`); w.Code != http.StatusForbidden {
		t.Fatalf("reused token: %d", w.Code)
	}
}

func TestSessionCookieSecureOverTLS(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	h := a.Handler()

	w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse"))
	if w.Code != 200 {
		t.Fatalf("init: %d", w.Code)
	}
	if sessionFrom(t, w).Secure {
		t.Fatal("plain-HTTP session cookie must not be Secure")
	}

	r := httptest.NewRequest("POST", "https://localhost:9400/api/auth/login", strings.NewReader(`{"password":"correct horse"}`))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("login: %d", w.Code)
	}
	session := sessionFrom(t, w)
	if !session.Secure {
		t.Fatal("TLS session cookie must be Secure")
	}

	r = httptest.NewRequest("POST", "https://localhost:9400/api/auth/logout", nil)
	r.AddCookie(session)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !sessionFrom(t, w).Secure {
		t.Fatal("TLS logout cookie must be Secure")
	}
}

func TestSessionCookieSecureWithAllowedHosts(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true), WithAllowedHosts([]string{"artex.example.com"}))
	h := a.Handler()

	w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse"))
	if w.Code != 200 {
		t.Fatalf("init: %d", w.Code)
	}
	session := sessionFrom(t, w)
	if !session.Secure {
		t.Fatal("session cookie behind a reverse proxy must be Secure")
	}

	w = authDo(h, "POST", "/api/auth/logout", "", session)
	if !sessionFrom(t, w).Secure {
		t.Fatal("logout cookie behind a reverse proxy must be Secure")
	}
}

func TestSessionCookieSecureOverride(t *testing.T) {
	for _, tt := range []struct {
		name   string
		secure bool
		url    string
		hosts  []string
	}{
		{name: "forced on over plain HTTP", secure: true, url: "http://localhost:9400"},
		{name: "forced off over TLS", secure: false, url: "https://localhost:9400"},
		{name: "forced off with allowed hosts", secure: false, url: "http://localhost:9400", hosts: []string{"artex.example.com"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true), WithAllowedHosts(tt.hosts), WithCookieSecure(tt.secure))
			h := a.Handler()

			r := httptest.NewRequest("POST", tt.url+"/api/auth/init", strings.NewReader(initBody(t, a, "correct horse")))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("init: %d %s", w.Code, w.Body)
			}
			session := sessionFrom(t, w)
			if session.Secure != tt.secure {
				t.Fatalf("session Secure = %v, want %v", session.Secure, tt.secure)
			}

			r = httptest.NewRequest("POST", tt.url+"/api/auth/logout", nil)
			r.AddCookie(session)
			w = httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if got := sessionFrom(t, w).Secure; got != tt.secure {
				t.Fatalf("logout Secure = %v, want %v", got, tt.secure)
			}
		})
	}
}

func TestSetupTokenSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	first, err := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true)).IssueSetupToken()
	if err != nil || first == "" {
		t.Fatalf("token %q: %v", first, err)
	}
	if set, tok := LoginState(dir); set || tok != first {
		t.Fatalf("LoginState = %v %q, want false %q", set, tok, first)
	}
	a := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true))
	if again, err := a.IssueSetupToken(); err != nil || again != first {
		t.Fatalf("after restart %q: %v, want %q", again, err, first)
	}
	if w := authDo(a.Handler(), "POST", "/api/auth/init", `{"password":"correct horse","setup_token":"`+first+`"}`); w.Code != http.StatusOK {
		t.Fatalf("init: %d %s", w.Code, w.Body)
	}
	if set, tok := LoginState(dir); !set || tok != "" {
		t.Fatalf("LoginState after init = %v %q", set, tok)
	}
	if err := a.files.Delete(authFile); err != nil {
		t.Fatal(err)
	}
	if next, err := a.IssueSetupToken(); err != nil || next == "" || next == first {
		t.Fatalf("token after reset %q: %v", next, err)
	}
}

func TestSetupTokenFileRemovedWithoutAuth(t *testing.T) {
	dir := t.TempDir()
	if _, err := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true)).IssueSetupToken(); err != nil {
		t.Fatal(err)
	}
	if tok, err := New(nil, nil, 1, 1, WithDataDir(dir)).IssueSetupToken(); err != nil || tok != "" {
		t.Fatalf("token without auth %q: %v", tok, err)
	}
	if _, tok := LoginState(dir); tok != "" {
		t.Fatalf("stale setup token %q", tok)
	}
}

const authedPath = "/api/llm/settings"

func loginCookie(t *testing.T, h http.Handler, password string) *http.Cookie {
	t.Helper()
	w := authDo(h, "POST", "/api/auth/login", `{"password":"`+password+`"}`)
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	return sessionFrom(t, w)
}

func TestAuthLogoutRevokesOnlyThatSession(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	h := a.Handler()
	if w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse")); w.Code != 200 {
		t.Fatalf("init: %d", w.Code)
	}
	first := loginCookie(t, h, "correct horse")
	second := loginCookie(t, h, "correct horse")
	if first.Value == second.Value {
		t.Fatal("two logins share a session token")
	}

	if w := authDo(h, "POST", "/api/auth/logout", "", first); w.Code != 200 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := authDo(h, "GET", authedPath, "", first); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked cookie: %d", w.Code)
	}
	if w := authDo(h, "POST", "/api/auth/change-password", `{"current_password":"correct horse","new_password":"battery staple"}`, first); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked cookie changed the password: %d", w.Code)
	}
	if w := authDo(h, "GET", authedPath, "", second); w.Code != http.StatusOK {
		t.Fatalf("other session after logout: %d", w.Code)
	}

	cfg, _ := a.loadAuth()
	if len(cfg.Sessions) != 2 {
		t.Fatalf("sessions after logout: %d, want 2 (init and second login)", len(cfg.Sessions))
	}
	raw, err := os.ReadFile(filepath.Join(a.files.root, authFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), second.Value) {
		t.Fatal("auth.json holds a raw session token")
	}
}

func TestAuthChangePasswordRevokesOtherSessions(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	h := a.Handler()
	if w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse")); w.Code != 200 {
		t.Fatalf("init: %d", w.Code)
	}
	mine := loginCookie(t, h, "correct horse")
	other := loginCookie(t, h, "correct horse")

	w := authDo(h, "POST", "/api/auth/change-password", `{"current_password":"correct horse","new_password":"battery staple"}`, mine)
	if w.Code != 200 {
		t.Fatalf("change: %d", w.Code)
	}
	fresh := sessionFrom(t, w)
	for name, c := range map[string]*http.Cookie{"other": other, "old own": mine} {
		if w := authDo(h, "GET", authedPath, "", c); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s session after password change: %d", name, w.Code)
		}
	}
	if w := authDo(h, "GET", authedPath, "", fresh); w.Code != http.StatusOK {
		t.Fatalf("new session after password change: %d", w.Code)
	}
}

func TestAuthSessionLifetimeCap(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true))
	h := a.Handler()
	w := authDo(h, "POST", "/api/auth/init", initBody(t, a, "correct horse"))
	if w.Code != 200 {
		t.Fatalf("init: %d", w.Code)
	}
	cookie := sessionFrom(t, w)
	setSession := func(created, expires time.Time) {
		t.Helper()
		cfg, _ := a.loadAuth()
		cfg.Sessions[0].Created, cfg.Sessions[0].Expires = created, expires
		if err := a.files.WriteJSON(authFile, cfg); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now()
	created := now.Add(-sessionMaxLifetime + 2*time.Hour)
	setSession(created, now.Add(time.Minute))
	w = authDo(h, "GET", authedPath, "", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("session within its lifetime: %d", w.Code)
	}
	limit := created.Add(sessionMaxLifetime)
	if renewed := sessionFrom(t, w); renewed.Expires.After(limit.Add(time.Second)) {
		t.Fatalf("cookie renewed past the lifetime cap: %v > %v", renewed.Expires, limit)
	}
	if cfg, _ := a.loadAuth(); !cfg.Sessions[0].Expires.Equal(limit) {
		t.Fatalf("stored expiry %v, want %v", cfg.Sessions[0].Expires, limit)
	}

	setSession(now.Add(-sessionMaxLifetime-time.Second), now.Add(sessionTTL))
	if w := authDo(h, "GET", authedPath, "", cookie); w.Code != http.StatusUnauthorized {
		t.Fatalf("session past its lifetime: %d", w.Code)
	}

	setSession(now.Add(-time.Hour), now.Add(-time.Second))
	if w := authDo(h, "GET", authedPath, "", cookie); w.Code != http.StatusUnauthorized {
		t.Fatalf("idle-expired session: %d", w.Code)
	}
}

func TestAuthSessionSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	a := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true))
	w := authDo(a.Handler(), "POST", "/api/auth/init", initBody(t, a, "correct horse"))
	if w.Code != 200 {
		t.Fatalf("init: %d", w.Code)
	}
	cookie := sessionFrom(t, w)
	b := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true))
	if w := authDo(b.Handler(), "GET", authedPath, "", cookie); w.Code != http.StatusOK {
		t.Fatalf("session after restart: %d", w.Code)
	}
}
