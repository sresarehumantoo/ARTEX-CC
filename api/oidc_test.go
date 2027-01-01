package api

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

const (
	testOIDCClient = "artex-cc"
	testOIDCSecret = "cl1ent-s3cret-of-the-test"
	testOIDCSub    = "3f1c9a52-user"
)

var testAllowedHosts = []string{"127.0.0.1"}

type claimSet = map[string]any

// fakeOIDC is a sign-in provider that checks what ARTEX sends and signs in
// testOIDCSub without asking.
type fakeOIDC struct {
	t    *testing.T
	srv  *httptest.Server
	key  *rsa.PrivateKey
	down atomic.Bool
	hits atomic.Int32
	// exchanges counts the token requests.
	exchanges atomic.Int32

	mu       sync.Mutex
	codes    map[string]url.Values
	used     map[string]bool
	idClaims func(claimSet)
	sign     func(claimSet) string
	userInfo claimSet
	metadata func(claimSet)
	token    http.HandlerFunc
	// slow, when set, holds each token request until it is closed.
	slow chan struct{}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func jwtParts(header, claims claimSet) string {
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	return b64(h) + "." + b64(c)
}

func signRS256(key *rsa.PrivateKey, claims claimSet) string {
	in := jwtParts(claimSet{"alg": "RS256", "kid": "k1", "typ": "JWT"}, claims)
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return in + "." + b64(sig)
}

func signHS256(secret []byte, claims claimSet) string {
	in := jwtParts(claimSet{"alg": "HS256", "kid": "k1", "typ": "JWT"}, claims)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(in))
	return in + "." + b64(mac.Sum(nil))
}

func newFakeOIDC(t *testing.T) *fakeOIDC {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeOIDC{t: t, key: key, codes: map[string]url.Values{}, used: map[string]bool{},
		userInfo: claimSet{"sub": testOIDCSub, "groups": []string{"admins", "dev"}}}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) { writeJSON(w, http.StatusOK, v) }
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		m := claimSet{
			"issuer": p.srv.URL, "authorization_endpoint": p.srv.URL + "/authorize", "token_endpoint": p.srv.URL + "/token",
			"jwks_uri": p.srv.URL + "/keys", "userinfo_endpoint": p.srv.URL + "/userinfo",
			"id_token_signing_alg_values_supported": []string{"none", "HS256", "RS256"},
		}
		if p.metadata != nil {
			p.metadata(m)
		}
		reply(w, m)
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, r *http.Request) {
		reply(w, claimSet{"keys": []claimSet{{"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}})
	})
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("response_type") != "code" || q.Get("client_id") != testOIDCClient || q.Get("code_challenge_method") != "S256" ||
			len(q.Get("code_challenge")) != 43 || len(q.Get("state")) < 22 || len(q.Get("nonce")) < 22 || !strings.Contains(q.Get("scope"), "openid") {
			t.Errorf("authorization request: %v", q)
		}
		code := "c0de-" + rand.Text()
		p.mu.Lock()
		p.codes[code] = q
		p.mu.Unlock()
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {p.srv.URL}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		p.exchanges.Add(1)
		if p.slow != nil {
			<-p.slow
		}
		if p.token != nil {
			p.token(w, r)
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		code := r.PostFormValue("code")
		q, ok := p.codes[code]
		id, secret, basic := r.BasicAuth()
		if !basic && p.metadata != nil {
			id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
		}
		sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		if !ok || p.used[code] || id != testOIDCClient || secret != testOIDCSecret || b64(sum[:]) != q.Get("code_challenge") || r.PostFormValue("redirect_uri") != q.Get("redirect_uri") {
			writeJSON(w, http.StatusBadRequest, claimSet{"error": "invalid_grant", "error_description": "code " + code + " refused"})
			return
		}
		p.used[code] = true
		claims := claimSet{"iss": p.srv.URL, "sub": testOIDCSub, "aud": testOIDCClient, "nonce": q.Get("nonce"),
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
		if p.idClaims != nil {
			p.idClaims(claims)
		}
		out := claimSet{"access_token": "acc3ss-t0ken", "token_type": "Bearer", "expires_in": 3600}
		if p.sign != nil {
			if raw := p.sign(claims); raw != "" {
				out["id_token"] = raw
			}
		} else {
			out["id_token"] = signRS256(key, claims)
		}
		reply(w, out)
	})
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer acc3ss-t0ken" || p.userInfo == nil {
			http.Error(w, "refused "+r.Header.Get("Authorization"), http.StatusUnauthorized)
			return
		}
		reply(w, p.userInfo)
	})
	p.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.hits.Add(1)
		if p.down.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

// oidcServer is an ARTEX web server that signs in with a fakeOIDC.
type oidcServer struct {
	*httptest.Server
	t       *testing.T
	api     *API
	dir     string
	env     map[string]string
	logs    *bytes.Buffer
	handler atomic.Pointer[http.Handler]
}

func secretFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(privateDir(t), "secret")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func startOIDCServer(t *testing.T, issuer, allow string) *oidcServer {
	t.Helper()
	s := &oidcServer{t: t, dir: t.TempDir(), logs: &bytes.Buffer{}}
	var logMu sync.Mutex
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&logMu, s.logs}, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*s.handler.Load()).ServeHTTP(w, r) }))
	t.Cleanup(s.Close)
	s.env = map[string]string{"ARTEX_OIDC_ISSUER": issuer, "ARTEX_OIDC_CLIENT_ID": testOIDCClient,
		"ARTEX_OIDC_CLIENT_SECRET_FILE": secretFile(t, testOIDCSecret+"\n"), "ARTEX_OIDC_ALLOW": allow, "ARTEX_PUBLIC_URL": s.URL + "/"}
	if err := NewFileStore(s.dir).WriteJSON(authFile, AuthConfig{PasswordHash: testHash(t, "correct horse")}); err != nil {
		t.Fatal(err)
	}
	s.restart()
	return s
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// restart is what serve does at a start with the current environment.
func (s *oidcServer) restart() {
	s.t.Helper()
	cfg, err := ReadOIDCConfig(func(n string) string { return s.env[n] }, testAllowedHosts, tools.ExecConfig{})
	if err != nil {
		s.t.Fatal(err)
	}
	s.api = New(nil, nil, 1, 1, WithDataDir(s.dir), WithAuthRequired(true), WithAllowedHosts(testAllowedHosts), WithOIDC(cfg))
	if s.api.oidc != nil {
		// Both servers have the certificate of httptest.
		s.api.oidc.http.Transport = shortAnswers{s.Client().Transport}
	}
	if err := s.api.EndStaleOIDCSessions(); err != nil {
		s.t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", s.api.Handler())
	mux.Handle("/oidc/", s.api.OIDCHandler())
	mux.HandleFunc("/", func(http.ResponseWriter, *http.Request) {})
	h := http.Handler(mux)
	s.handler.Store(&h)
}

func (s *oidcServer) sessions() []authSession {
	cfg, _ := s.api.loadAuth()
	return slices.Concat(cfg.Sessions, cfg.OIDCSessions)
}

// browser keeps cookies and follows redirects one at a time.
type browser struct {
	t      *testing.T
	s      *oidcServer
	client *http.Client
}

func (s *oidcServer) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: s.t, s: s, client: &http.Client{Transport: s.Client().Transport, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *browser) get(u string, header ...string) (int, string) {
	b.t.Helper()
	if strings.HasPrefix(u, "/") {
		u = b.s.URL + u
	}
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode, res.Header.Get("Location")
}

// toCallback goes through the provider and returns the callback address
// without opening it.
func (b *browser) toCallback(next string) string {
	b.t.Helper()
	code, loc := b.get("/oidc/login?next="+url.QueryEscape(next), "Sec-Fetch-Site", "same-origin")
	if code != http.StatusFound || strings.HasPrefix(loc, "/") {
		b.t.Fatalf("/oidc/login: %d to %q", code, loc)
	}
	if _, loc = b.get(loc); !strings.HasPrefix(loc, b.s.URL+"/oidc/callback?") {
		b.t.Fatalf("the provider went to %q", loc)
	}
	return loc
}

func (b *browser) callback(u string) string {
	b.t.Helper()
	code, loc := b.get(u, "Sec-Fetch-Site", "cross-site")
	if code != http.StatusFound {
		b.t.Fatalf("callback: %d", code)
	}
	return loc
}

func (b *browser) signIn() string {
	b.t.Helper()
	return b.callback(b.toCallback("/"))
}

func (b *browser) cookie(name string) string {
	u, _ := url.Parse(b.s.URL)
	for _, c := range b.client.Jar.Cookies(u) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

// flows are the cookies of sign-ins under way.
func (b *browser) flows() []*http.Cookie {
	u, _ := url.Parse(b.s.URL)
	return slices.DeleteFunc(b.client.Jar.Cookies(u), func(c *http.Cookie) bool { return !strings.HasPrefix(c.Name, oidcFlowCookie) })
}

func (b *browser) setCookie(name, value string) {
	u, _ := url.Parse(b.s.URL)
	b.client.Jar.SetCookies(u, []*http.Cookie{{Name: name, Path: "/", Secure: true, Value: value}})
}

func (b *browser) signedIn() bool {
	b.t.Helper()
	code, _ := b.get("/api/mcp/servers")
	return code == http.StatusOK
}

func (b *browser) password(password string) int {
	b.t.Helper()
	res, err := b.client.Post(b.s.URL+"/api/auth/login", "application/json", strings.NewReader(`{"password":"`+password+`"}`))
	if err != nil {
		b.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func (s *oidcServer) wantRefused(b *browser, name, loc, reason string) {
	s.t.Helper()
	if loc != "/login?sso="+reason {
		s.t.Errorf("%s: sent to %q, want %s; log: %s", name, loc, reason, s.logs)
	}
	if b.cookie(sessionCookie) != "" || b.signedIn() || len(s.sessions()) != 0 {
		s.t.Errorf("%s: a session was started", name)
	}
}

func (s *oidcServer) wantNoSecrets(name string) {
	s.t.Helper()
	for _, secret := range []string{"c0de-", "acc3ss-t0ken", testOIDCSecret, "eyJ", "code_verifier"} {
		if strings.Contains(s.logs.String(), secret) {
			s.t.Errorf("%s: the log holds %q: %s", name, secret, s.logs)
		}
	}
}

func TestOIDCSignIn(t *testing.T) {
	for allow, entry := range map[string]string{
		"sub:" + testOIDCSub:                     "sub:" + testOIDCSub,
		"group:admins":                           "group:admins",
		"group:none, group:dev":                  "group:dev",
		"group:admins,sub:x, sub:" + testOIDCSub: "sub:" + testOIDCSub,
	} {
		p := newFakeOIDC(t)
		s := startOIDCServer(t, p.srv.URL, allow)
		b := s.browser()
		if b.signedIn() {
			t.Fatal("open without a login")
		}
		if loc := b.callback(b.toCallback("/findings?id=3")); loc != "/findings?id=3" {
			t.Fatalf("%s: went to %q: %s", allow, loc, s.logs)
		}
		if !b.signedIn() {
			t.Fatalf("%s: not signed in", allow)
		}
		got := s.sessions()
		if len(got) != 1 || got[0].OIDC == nil || *got[0].OIDC != (oidcLogin{p.srv.URL, testOIDCClient, testOIDCSub, entry}) {
			t.Fatalf("%s: sessions %+v", allow, got)
		}
		if len(b.flows()) != 0 {
			t.Error("the sign-in cookie is still there")
		}
		s.wantNoSecrets(allow)
		if s.browser().signedIn() {
			t.Error("another browser is signed in")
		}
	}
}

func TestOIDCFailuresKeepThePage(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:someone-else")
	const page = "/findings?id=3"
	want := func(reason string) string { return "/login?next=%2Ffindings%3Fid%3D3&sso=" + reason }
	b := s.browser()
	if loc := b.callback(b.toCallback(page)); loc != want("refused") {
		t.Errorf("refused: %q", loc)
	}
	logged := s.logs.Len()
	for range oidcAttemptsGlobal + 1 {
		u, _ := url.Parse(b.toCallback(page))
		q := u.Query()
		q.Del("code")
		q.Set("error", "access_denied")
		u.RawQuery = q.Encode()
		if loc := b.callback(u.String()); loc != want("canceled") {
			t.Fatalf("canceled at the provider: %q", loc)
		}
	}
	if s.logs.Len() != logged {
		t.Errorf("canceling is logged: %s", s.logs)
	}
	u := b.toCallback(page)
	p.down.Store(true)
	if loc := b.callback(u); loc != want("failed") {
		t.Errorf("failed: %q", loc)
	}
	s.restart()
	if _, loc := b.get("/oidc/login?next=" + url.QueryEscape(page)); loc != want("unavailable") {
		t.Errorf("unavailable: %q", loc)
	}
	if _, loc := b.get("/oidc/login?next=//evil.example"); loc != "/login?sso=unavailable" {
		t.Errorf("another server as the page: %q", loc)
	}
}

func TestOIDCClientAuthentication(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	b := s.browser()
	b.callback(strings.Replace(b.toCallback("/"), "c0de-", "c0de-x", 1))
	if n := p.exchanges.Load(); n != 1 {
		t.Errorf("a refused code was sent %d times", n)
	}
	if !strings.Contains(s.logs.String(), "invalid_grant") {
		t.Errorf("the log does not say why: %s", s.logs)
	}
	p = newFakeOIDC(t)
	p.metadata = func(m claimSet) { m["token_endpoint_auth_methods_supported"] = []string{"client_secret_post"} }
	if b := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub).browser(); b.signIn() != "/" || !b.signedIn() {
		t.Error("a provider that takes the secret only in the body was refused")
	}
}

func TestOIDCGroupsFromIDToken(t *testing.T) {
	p := newFakeOIDC(t)
	p.idClaims = func(c claimSet) { c["groups"] = []string{"dev"} }
	s := startOIDCServer(t, p.srv.URL, "group:admins")
	b := s.browser()
	s.wantRefused(b, "the ID token wins over UserInfo", b.signIn(), "refused")
}

func TestOIDCRefusesTheWrongToken(t *testing.T) {
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	claim := func(name string, v any) func(*fakeOIDC) {
		return func(p *fakeOIDC) { p.idClaims = func(c claimSet) { c[name] = v } }
	}
	without := func(name string) func(*fakeOIDC) {
		return func(p *fakeOIDC) { p.idClaims = func(c claimSet) { delete(c, name) } }
	}
	signed := func(sign func(*fakeOIDC, claimSet) string) func(*fakeOIDC) {
		return func(p *fakeOIDC) { p.sign = func(c claimSet) string { return sign(p, c) } }
	}
	for name, c := range map[string]struct {
		set    func(*fakeOIDC)
		reason string
	}{
		"nonce of another sign-in":  {claim("nonce", "AAAAAAAAAAAAAAAAAAAAAAAAAA"), "failed"},
		"no nonce":                  {without("nonce"), "failed"},
		"audience of another app":   {claim("aud", "other"), "failed"},
		"no audience":               {without("aud"), "failed"},
		"two audiences without azp": {claim("aud", []string{testOIDCClient, "other"}), "failed"},
		"azp of another app":        {claim("azp", "other"), "failed"},
		"another issuer":            {claim("iss", "https://evil.example"), "failed"},
		"no issuer":                 {without("iss"), "failed"},
		"expired":                   {claim("exp", time.Now().Add(-time.Minute).Unix()), "failed"},
		"no expiry":                 {without("exp"), "failed"},
		"not valid yet":             {claim("nbf", time.Now().Add(time.Hour).Unix()), "failed"},
		"no subject":                {without("sub"), "failed"},
		"long subject":              {claim("sub", strings.Repeat("x", 256)), "failed"},
		"another user":              {claim("sub", "someone-else"), "refused"},
		"subject in capitals":       {claim("sub", strings.ToUpper(testOIDCSub)), "refused"},
		"longer subject":            {claim("sub", testOIDCSub+"x"), "refused"},
		"signed by another key":     {signed(func(_ *fakeOIDC, c claimSet) string { return signRS256(other, c) }), "failed"},
		"no signature":              {signed(func(_ *fakeOIDC, c claimSet) string { return jwtParts(claimSet{"alg": "RS256", "kid": "k1"}, c) + "." }), "failed"},
		"algorithm none":            {signed(func(_ *fakeOIDC, c claimSet) string { return jwtParts(claimSet{"alg": "none"}, c) + "." }), "failed"},
		"HS256 with the secret":     {signed(func(_ *fakeOIDC, c claimSet) string { return signHS256([]byte(testOIDCSecret), c) }), "failed"},
		"HS256 with the public key": {signed(func(p *fakeOIDC, c claimSet) string { return signHS256(p.key.N.Bytes(), c) }), "failed"},
		"changed after signing": {signed(func(p *fakeOIDC, c claimSet) string {
			c["sub"] = "someone-else"
			parts := strings.Split(signRS256(p.key, c), ".")
			c["sub"] = testOIDCSub
			return jwtParts(claimSet{"alg": "RS256", "kid": "k1"}, c) + "." + parts[2]
		}), "failed"},
		"no ID token": {signed(func(*fakeOIDC, claimSet) string { return "" }), "failed"},
		"not a token": {signed(func(*fakeOIDC, claimSet) string { return "eyJ" }), "failed"},
	} {
		p := newFakeOIDC(t)
		c.set(p)
		s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
		b := s.browser()
		s.wantRefused(b, name, b.signIn(), c.reason)
		s.wantNoSecrets(name)
		if c.reason == "refused" && !strings.Contains(s.logs.String(), "sub:") {
			t.Errorf("%s: the log does not name the subject: %s", name, s.logs)
		}
		if b.password("correct horse") != http.StatusOK || !b.signedIn() {
			t.Errorf("%s: the password does not work afterward", name)
		}
	}
	p := newFakeOIDC(t)
	p.idClaims = func(c claimSet) { c["aud"], c["azp"] = []string{testOIDCClient, "other"}, testOIDCClient }
	if b := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub).browser(); b.signIn() != "/" || !b.signedIn() {
		t.Error("two audiences with our azp were refused")
	}
}

func TestOIDCRefusesTheWrongGroups(t *testing.T) {
	for name, c := range map[string]struct {
		info   claimSet
		reason string
	}{
		"no claim":               {claimSet{"sub": testOIDCSub}, "refused"},
		"null":                   {claimSet{"sub": testOIDCSub, "groups": nil}, "refused"},
		"empty":                  {claimSet{"sub": testOIDCSub, "groups": []string{}}, "refused"},
		"a string":               {claimSet{"sub": testOIDCSub, "groups": "admins"}, "failed"},
		"an object":              {claimSet{"sub": testOIDCSub, "groups": claimSet{"admins": true}}, "failed"},
		"a mixed list":           {claimSet{"sub": testOIDCSub, "groups": []any{"admins", 1}}, "failed"},
		"part of the name":       {claimSet{"sub": testOIDCSub, "groups": []string{"admin", "admins2", "x,group:admins"}}, "refused"},
		"another case":           {claimSet{"sub": testOIDCSub, "groups": []string{"Admins"}}, "refused"},
		"claim in another case":  {claimSet{"sub": testOIDCSub, "Groups": []string{"admins"}}, "refused"},
		"UserInfo of another":    {claimSet{"sub": "someone-else", "groups": []string{"admins"}}, "failed"},
		"UserInfo of nobody":     {claimSet{"groups": []string{"admins"}}, "failed"},
		"UserInfo that refuses":  {nil, "failed"},
		"a group named as a sub": {claimSet{"sub": testOIDCSub, "groups": []string{"sub:owner"}}, "refused"},
	} {
		p := newFakeOIDC(t)
		p.userInfo = c.info
		s := startOIDCServer(t, p.srv.URL, "group:admins,sub:owner")
		b := s.browser()
		s.wantRefused(b, name, b.signIn(), c.reason)
		s.wantNoSecrets(name)
	}
}

func TestOIDCBindsTheSignInToTheBrowser(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)

	victim := s.browser()
	s.wantRefused(victim, "login CSRF: the attacker's callback in a browser without a sign-in", victim.callback(s.browser().toCallback("/")), "failed")
	victim = s.browser()
	victim.toCallback("/")
	s.wantRefused(victim, "login CSRF: the attacker's callback during a sign-in", victim.callback(s.browser().toCallback("/")), "failed")

	change := func(u string, set func(url.Values)) string {
		parsed, _ := url.Parse(u)
		q := parsed.Query()
		set(q)
		parsed.RawQuery = q.Encode()
		return parsed.String()
	}
	for name, set := range map[string]func(url.Values){
		"wrong state":    func(q url.Values) { q.Set("state", "AAAAAAAAAAAAAAAAAAAAAAAAAA") },
		"no state":       func(q url.Values) { q.Del("state") },
		"another issuer": func(q url.Values) { q.Set("iss", "https://evil.example") },
		"no code":        func(q url.Values) { q.Del("code") },
		"made-up code":   func(q url.Values) { q.Set("code", "c0de-x") },
		"provider error": func(q url.Values) { q.Set("error", "server_error") },
		"the attacker's code in our sign-in": func(q url.Values) {
			u, _ := url.Parse(s.browser().toCallback("/"))
			q.Set("code", u.Query().Get("code"))
		},
	} {
		b := s.browser()
		s.wantRefused(b, name, b.callback(change(b.toCallback("/"), set)), "failed")
	}
	s.wantNoSecrets("states")

	b := s.browser()
	u := b.toCallback("/")
	flow := b.flows()[0]
	if loc := b.callback(u); loc != "/" {
		t.Fatalf("sign-in: %q", loc)
	}
	if loc := b.callback(u); loc != "/login?sso=failed" {
		t.Errorf("the same callback again: %q", loc)
	}
	s.forget()
	thief := s.browser()
	thief.setCookie(flow.Name, flow.Value)
	if loc := thief.callback(u); loc != "/login?sso=failed" || thief.signedIn() {
		t.Errorf("a code used twice, with the cookie: %q", loc)
	}
}

func TestOIDCTrustsOnlyItsOwnCookies(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	b := s.browser()
	u := b.toCallback("/")
	flow := b.flows()[0]
	value, sig, _ := strings.Cut(flow.Value, ".")
	data, _ := base64.RawURLEncoding.DecodeString(value)
	evil := b64(bytes.Replace(data, []byte(`"next":"/"`), []byte(`"next":"//evil.example"`), 1))
	for name, v := range map[string]string{
		"empty": "", "no signature": value, "another path": evil + "." + sig, "another signature": value + "." + b64([]byte("x")), "of another sign-in": s.otherFlow(t).Value,
	} {
		b := s.browser()
		b.setCookie(flow.Name, v)
		s.wantRefused(b, name, b.callback(u), "failed")
	}
	if n := p.exchanges.Load(); n != 0 {
		t.Errorf("made-up cookies caused %d token requests", n)
	}

	old, err := s.api.oidc.writeFlow("OLD", oidcFlow{Nonce: "n", Verifier: "v", Next: "/", Started: time.Now().Add(-oidcLoginWindow)})
	if err != nil {
		t.Fatal(err)
	}
	b = s.browser()
	b.setCookie(old.Name, old.Value)
	s.wantRefused(b, "a sign-in from 10 minutes ago", b.callback(s.URL+"/oidc/callback?code=x&state=OLD"), "failed")
	if n := p.exchanges.Load(); n != 0 {
		t.Errorf("an old sign-in caused %d token requests", n)
	}
}

func (s *oidcServer) otherFlow(t *testing.T) *http.Cookie {
	t.Helper()
	b := s.browser()
	b.toCallback("/")
	return b.flows()[0]
}

func TestOIDCSeveralTabs(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	b := s.browser()
	first, second := b.toCallback("/findings"), b.toCallback("/graph")
	if loc := b.callback(s.URL + "/oidc/callback?state=other&code=x"); loc != "/login?sso=failed" {
		t.Errorf("foreign callback: %q", loc)
	}
	if loc := b.callback(second); loc != "/graph" {
		t.Errorf("second tab: %q", loc)
	}
	if loc := b.callback(first); loc != "/findings" {
		t.Errorf("first tab: %q", loc)
	}

	var tabs []string
	for range maxOIDCFlows + 2 {
		tabs = append(tabs, b.toCallback("/"))
	}
	if n := len(b.flows()); n != maxOIDCFlows {
		t.Errorf("%d sign-ins under way, want %d", n, maxOIDCFlows)
	}
	if loc := b.callback(tabs[1]); loc != "/login?sso=failed" {
		t.Errorf("a tab past the cap: %q", loc)
	}
	if loc := b.callback(tabs[2]); loc != "/" {
		t.Errorf("the oldest tab within the cap: %q", loc)
	}
	size := 0
	for range maxOIDCFlows {
		b.toCallback("/" + strings.Repeat("x", maxOIDCReturnPath-1))
	}
	for _, c := range b.flows() {
		size += len(c.Name) + len(c.Value) + 3
	}
	if size > 6<<10 {
		t.Errorf("the cookies take %d bytes", size)
	}
}

// forget ends the time in which a repeated callback gets the same outcome.
func (s *oidcServer) forget() {
	c := s.api.oidc
	c.outcomesMu.Lock()
	defer c.outcomesMu.Unlock()
	clear(c.outcomes)
}

// send opens the callback u with the cookies of b as they are now.
func (b *browser) send(ctx context.Context, u string, flows []*http.Cookie) *http.Response {
	r := httptest.NewRequestWithContext(ctx, "GET", strings.TrimPrefix(u, b.s.URL), nil)
	for _, c := range flows {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	b.s.api.OIDCHandler().ServeHTTP(w, r)
	return w.Result()
}

func sessionToken(res *http.Response) string {
	for _, c := range res.Cookies() {
		if c.Name == sessionCookie {
			return c.Value
		}
	}
	return ""
}

func (s *oidcServer) wantOneSignIn(p *fakeOIDC, name string) {
	s.t.Helper()
	if n, m := p.exchanges.Load(), len(s.sessions()); n != 1 || m != 1 {
		s.t.Errorf("%s: %d token requests and %d sessions, want one each: %s", name, n, m, s.logs)
	}
	if strings.Contains(s.logs.String(), "failed") {
		s.t.Errorf("%s: %s", name, s.logs)
	}
}

// Firefox sends the callback twice from Authelia's portal and drops the first.
func TestOIDCRepeatedCallback(t *testing.T) {
	for _, canceled := range []bool{true, false} {
		p := newFakeOIDC(t)
		p.slow = make(chan struct{})
		s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
		b := s.browser()
		u, flows := b.toCallback("/findings"), b.flows()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var answers [2]*http.Response
		var wg sync.WaitGroup
		wg.Go(func() { answers[0] = b.send(ctx, u, flows) })
		for p.exchanges.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		if canceled {
			cancel()
		}
		wg.Go(func() { answers[1] = b.send(t.Context(), u, flows) })
		time.Sleep(50 * time.Millisecond)
		close(p.slow)
		wg.Wait()
		token := sessionToken(answers[1])
		if loc := answers[1].Header.Get("Location"); loc != "/findings" || token == "" || token != sessionToken(answers[0]) {
			t.Errorf("canceled %v: the repeat goes to %q with session %q, the first had %q", canceled, loc, token, sessionToken(answers[0]))
		}
		s.wantOneSignIn(p, "twice at once")
	}
}

func TestOIDCRepeatAfterTheOutcome(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	b := s.browser()
	u, flows := b.toCallback("/"), b.flows()
	first, again := b.send(t.Context(), u, flows), b.send(t.Context(), u, flows)
	if again.Header.Get("Location") != "/" || sessionToken(again) == "" || sessionToken(again) != sessionToken(first) {
		t.Errorf("a repeat just after: to %q", again.Header.Get("Location"))
	}
	s.wantOneSignIn(p, "just after")

	// Only the very same callback shares the outcome.
	other := s.otherFlow(t)
	parsed, _ := url.Parse(u)
	q := parsed.Query()
	sameState, err := s.api.oidc.writeFlow(q.Get("state"), oidcFlow{Nonce: "n", Verifier: "v", Next: "/", Started: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	q.Set("code", "c0de-other")
	otherCode := "/oidc/callback?" + q.Encode()
	for name, res := range map[string]*http.Response{
		"no cookie":                b.send(t.Context(), u, nil),
		"another browser's cookie": b.send(t.Context(), u, []*http.Cookie{other}),
		"its value, this name":     b.send(t.Context(), u, []*http.Cookie{{Name: flows[0].Name, Value: other.Value}}),
		"another signed cookie":    b.send(t.Context(), u, []*http.Cookie{sameState}),
		"another code":             b.send(t.Context(), otherCode, flows),
	} {
		if loc := res.Header.Get("Location"); loc != "/login?sso=failed" || sessionToken(res) != "" {
			t.Errorf("%s: to %q with session %q", name, loc, sessionToken(res))
		}
	}
	if n := p.exchanges.Load(); n != 3 {
		t.Errorf("%d token requests, want the first, the other cookie and the other code", n)
	}

	if err := s.api.endSession(hashSessionToken(sessionToken(first))); err != nil {
		t.Fatal(err)
	}
	if res := b.send(t.Context(), u, flows); res.Header.Get("Location") != "/login" || sessionToken(res) != "" {
		t.Errorf("a repeat after the logout: to %q with session %q", res.Header.Get("Location"), sessionToken(res))
	}
}

func TestOIDCRepeatAfterTheWindow(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	s.api.oidc.shareFor = time.Millisecond
	b := s.browser()
	u, flows := b.toCallback("/"), b.flows()
	b.send(t.Context(), u, flows)
	remembered := func() int {
		s.api.oidc.outcomesMu.Lock()
		defer s.api.oidc.outcomesMu.Unlock()
		return len(s.api.oidc.outcomes)
	}
	for i := 0; remembered() != 0; i++ {
		if i > 2000 {
			t.Fatal("the outcome stays in memory")
		}
		time.Sleep(time.Millisecond)
	}
	if res := b.send(t.Context(), u, flows); res.Header.Get("Location") != "/login?sso=failed" || sessionToken(res) != "" {
		t.Errorf("to %q with session %q", res.Header.Get("Location"), sessionToken(res))
	}
	if n := p.exchanges.Load(); n != 2 {
		t.Errorf("%d token requests", n)
	}
	if d := oidcShareFor; d > 30*time.Second {
		t.Errorf("outcomes are kept for %s", d)
	}
}

func TestOIDCFailureIsSharedAsItIs(t *testing.T) {
	for allow, reason := range map[string]string{"sub:someone-else": "refused", "group:x": "failed"} {
		p := newFakeOIDC(t)
		p.userInfo = nil
		s := startOIDCServer(t, p.srv.URL, allow)
		b := s.browser()
		u, flows := b.toCallback("/"), b.flows()
		for range 5 {
			if res := b.send(t.Context(), u, flows); res.Header.Get("Location") != "/login?sso="+reason || sessionToken(res) != "" {
				t.Errorf("%s: to %q", allow, res.Header.Get("Location"))
			}
		}
		if n, lines := p.exchanges.Load(), strings.Count(s.logs.String(), "single sign-on "+reason); n != 1 || lines != 1 {
			t.Errorf("%s: %d token requests and %d log lines", allow, n, lines)
		}
		if n := s.api.oidc.attempts.windows[globalAttemptKey].attempts; n != 1 {
			t.Errorf("%s: counted %d times", allow, n)
		}
	}
}

func TestOIDCOutcomesAreBounded(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	for range maxOIDCOutcomes + 5 {
		if loc := s.browser().signIn(); loc != "/" {
			t.Fatalf("to %q", loc)
		}
	}
	if n := len(s.api.oidc.outcomes); n != maxOIDCOutcomes {
		t.Errorf("%d outcomes in memory, want %d", n, maxOIDCOutcomes)
	}
}

func TestOIDCAttemptLimit(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	in := s.browser()
	in.signIn()
	attempt := func(addr string) string {
		state := rand.Text()
		c, err := s.api.oidc.writeFlow(state, oidcFlow{Nonce: "n", Verifier: "v", Next: "/", Started: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/oidc/callback?code=x&state="+state, nil)
		r.RemoteAddr = addr
		r.AddCookie(c)
		w := httptest.NewRecorder()
		s.api.OIDCHandler().ServeHTTP(w, r)
		return w.Header().Get("Location")
	}
	start := p.exchanges.Load()
	for range 3 * oidcAttemptsPerClient {
		attempt("192.0.2.1:1")
	}
	if n := p.exchanges.Load() - start; n != oidcAttemptsPerClient {
		t.Errorf("one client caused %d token requests, want %d", n, oidcAttemptsPerClient)
	}
	if loc := attempt("192.0.2.1:2"); loc != "/login?sso=limited" {
		t.Errorf("past the limit: %q", loc)
	}
	for i := range 40 {
		attempt("198.51.100." + strconv.Itoa(i) + ":1")
	}
	if n := p.exchanges.Load() - start; n != oidcAttemptsGlobal {
		t.Errorf("many clients caused %d token requests, want %d", n, oidcAttemptsGlobal)
	}
	if n := strings.Count(s.logs.String(), "single sign-on failed"); n != oidcAttemptsGlobal {
		t.Errorf("%d log lines for the failures, want %d", n, oidcAttemptsGlobal)
	}
	// The address of in, which signed in before, is not held by the cap of all.
	if b := s.browser(); b.signIn() != "/" {
		t.Error("a flood from elsewhere keeps a known address out")
	}
	for range oidcAttemptsPerClient {
		attempt("127.0.0.1:1")
	}
	out := s.browser()
	if loc := out.signIn(); loc != "/login?sso=limited" {
		t.Errorf("the address is past its limit: %q", loc)
	}
	if out.password("correct horse") != http.StatusOK || !out.signedIn() {
		t.Error("the limit holds the password login")
	}
	if loc := in.signIn(); loc != "/login?sso=limited" || !in.signedIn() {
		t.Errorf("the limit ended a session: %q", loc)
	}
}

func TestOIDCLogLimit(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	b := s.browser()
	for range 50 {
		b.callback(s.URL + "/oidc/callback?state=x&code=x")
	}
	if n := strings.Count(s.logs.String(), "single sign-on failed"); n != oidcAttemptsPerClient {
		t.Errorf("50 callbacks without a sign-in logged %d lines, want %d", n, oidcAttemptsPerClient)
	}
	if loc := b.signIn(); loc != "/" {
		t.Errorf("callbacks without a sign-in hold up a real one: %q", loc)
	}
}

func TestOIDCLongAnswers(t *testing.T) {
	page := bytes.Repeat([]byte("x"), 5<<20)
	var read atomic.Int64
	answers := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusInternalServerError)
		n, _ := w.Write(page)
		read.Store(int64(n))
	}
	big := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answers(w) }))
	defer big.Close()
	for name, set := range map[string]func(*fakeOIDC){
		"keys":     func(p *fakeOIDC) { p.metadata = func(m claimSet) { m["jwks_uri"] = big.URL } },
		"UserInfo": func(p *fakeOIDC) { p.metadata = func(m claimSet) { m["userinfo_endpoint"] = big.URL } },
		"token":    func(p *fakeOIDC) { p.token = func(w http.ResponseWriter, _ *http.Request) { answers(w) } },
	} {
		p := newFakeOIDC(t)
		set(p)
		s := startOIDCServer(t, p.srv.URL, "group:admins")
		b := s.browser()
		s.wantRefused(b, name, b.signIn(), "failed")
		if n := s.logs.Len(); n > 2000 {
			t.Errorf("%s: a 5 MiB error page logs %d bytes", name, n)
		}
	}
	s := startOIDCServer(t, big.URL, "group:admins")
	if _, loc := s.browser().get("/oidc/login"); loc != "/login?sso=unavailable" || s.logs.Len() > 2000 {
		t.Errorf("discovery: %q and %d bytes of log", loc, s.logs.Len())
	}

	res, err := (&http.Client{Transport: shortAnswers{big.Client().Transport}}).Get(big.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if n, _ := io.Copy(io.Discard, res.Body); n != maxOIDCAnswer {
		t.Errorf("read %d bytes of an answer", n)
	}
}

func TestOIDCLogsOnlyWholeEntries(t *testing.T) {
	p := newFakeOIDC(t)
	p.idClaims = func(c claimSet) {
		c["sub"], c["groups"] = "x,group:admins", []string{"dev", "y,sub:owner", "two words"}
	}
	s := startOIDCServer(t, p.srv.URL, "group:none")
	b := s.browser()
	s.wantRefused(b, "subject with a comma", b.signIn(), "refused")
	_, entries, _ := strings.Cut(s.logs.String(), "entries=")
	if !strings.Contains(entries, "group:dev") || !strings.Contains(entries, "group:two words") || strings.Contains(entries, "admins") || strings.Contains(entries, "owner") {
		t.Errorf("entries to paste: %s", entries)
	}
}

func TestOIDCClientThatLeaves(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.api.OIDCHandler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/oidc/login", nil).WithContext(ctx))
	if loc := s.browser().signIn(); loc != "/" {
		t.Errorf("a client that left made the provider unavailable: %q", loc)
	}
	if d := s.api.oidc.http.Timeout; d <= 0 || d > 30*time.Second {
		t.Errorf("requests to the provider wait %s", d)
	}
}

func TestOIDCSessionsInOlderVersions(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	sso, local := s.browser(), s.browser()
	sso.signIn()
	local.password("correct horse")
	// What 0.16.0 knows of auth.json.
	var old struct {
		PasswordHash string `json:"password_hash"`
		Sessions     []struct {
			Hash    string    `json:"hash"`
			Created time.Time `json:"created"`
			Expires time.Time `json:"expires"`
		} `json:"sessions,omitempty"`
	}
	if err := s.api.files.ReadJSON(authFile, &old); err != nil {
		t.Fatal(err)
	}
	if len(old.Sessions) != 1 || old.Sessions[0].Hash != hashSessionToken(local.cookie(sessionCookie)) {
		t.Errorf("0.16.0 reads %+v", old.Sessions)
	}
	if err := s.api.files.WriteJSON(authFile, old); err != nil {
		t.Fatal(err)
	}
	s.restart()
	if sso.signedIn() || !local.signedIn() {
		t.Error("the session of single sign-on survives an older version, or the other one does not")
	}

	// Builds of this feature before its release kept them with the others.
	sso.signIn()
	mixed, _ := s.api.loadAuth()
	mixed.Sessions, mixed.OIDCSessions = append(mixed.Sessions, mixed.OIDCSessions...), nil
	if err := s.api.files.WriteJSON(authFile, mixed); err != nil {
		t.Fatal(err)
	}
	if sso.signedIn() || !local.signedIn() {
		t.Error("a session of single sign-on counts as one of the password")
	}

	// An entry without who signed in proves nothing.
	cfg, _ := s.api.loadAuth()
	cfg.OIDCSessions, cfg.Sessions = cfg.Sessions[:1], nil
	if err := s.api.files.WriteJSON(authFile, cfg); err != nil {
		t.Fatal(err)
	}
	if local.signedIn() {
		t.Error("a session of single sign-on without a login works")
	}
}

func TestOIDCReturnPath(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	for next, want := range map[string]string{
		"/graph?node=1&x=%2F":   "/graph?node=1&x=%2F",
		"":                      "/",
		"graph":                 "/",
		"//evil.example":        "/",
		"///evil.example":       "/",
		`/\evil.example`:        "/",
		`\\evil.example`:        "/",
		"/\t/evil.example":      "/",
		"/\n/evil.example":      "/",
		"https://evil.example/": "/",
		"https:evil.example":    "/",
		"javascript:alert(1)":   "/",
		"/%2f/evil.example":     "/%2f/evil.example",
		"/a/..//evil.example":   "/evil.example",
		"/" + strings.Repeat("x", maxOIDCReturnPath): "/",
		"@evil.example":                    "/",
		"/login?next=https://evil.example": "/login?next=https://evil.example",
	} {
		b := s.browser()
		loc := b.callback(b.toCallback(next))
		if loc != want {
			t.Errorf("next=%q goes to %q, want %q", next, loc, want)
		}
		base, _ := url.Parse(s.URL)
		if u, err := base.Parse(loc); err != nil || u.Host != base.Host {
			t.Errorf("next=%q leaves the server: %q", next, loc)
		}
	}
}

func TestOIDCIgnoresRequestHeaders(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	r := httptest.NewRequest("GET", "/oidc/login", nil)
	r.Host = "evil.example"
	r.Header.Set("X-Forwarded-Host", "evil.example")
	r.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	s.api.OIDCHandler().ServeHTTP(w, r)
	u, _ := url.Parse(w.Header().Get("Location"))
	if got := u.Query().Get("redirect_uri"); got != s.URL+"/oidc/callback" {
		t.Errorf("redirect_uri %q", got)
	}
	for _, h := range []string{"Remote-User", "X-Forwarded-User", "X-Webauth-User", "X-Userinfo"} {
		if code, _ := s.browser().get("/api/mcp/servers", h, testOIDCSub); code != http.StatusUnauthorized {
			t.Errorf("%s: %d", h, code)
		}
	}
	if code, _ := s.browser().get("/api/mcp/servers", "Authorization", "Bearer "+signRS256(p.key, claimSet{"iss": p.srv.URL, "sub": testOIDCSub, "aud": testOIDCClient, "exp": time.Now().Add(time.Hour).Unix()})); code != http.StatusUnauthorized {
		t.Errorf("an ID token as a bearer: %d", code)
	}
}

func TestOIDCSameSiteChecks(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	for _, site := range []string{"cross-site", "same-site"} {
		for next, want := range map[string]string{
			"/findings?id=3": "/login?next=%2Ffindings%3Fid%3D3", "//evil.example": "/login", `/\evil.example`: "/login", "": "/login",
		} {
			b := s.browser()
			if _, loc := b.get("/oidc/login?next="+url.QueryEscape(next), "Sec-Fetch-Site", site); loc != want || len(b.flows()) != 0 {
				t.Errorf("a sign-in to %q started from a %s page: to %q with %d cookies", next, site, loc, len(b.flows()))
			}
		}
		b := s.browser()
		if code, loc := b.get(b.toCallback("/"), "Sec-Fetch-Site", site); code != http.StatusFound || loc != "/" {
			t.Errorf("%s callback: %d to %q", site, code, loc)
		}
		if code, _ := b.get("/api/mcp/servers", "Sec-Fetch-Site", site); code != http.StatusForbidden {
			t.Errorf("%s API read with an SSO session: %d", site, code)
		}
	}
	for _, method := range []string{"HEAD", "POST"} {
		b := s.browser()
		req, err := http.NewRequest(method, b.toCallback("/"), nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := b.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed || b.signedIn() {
			t.Errorf("%s callback: %d, signed in %v", method, res.StatusCode, b.signedIn())
		}
	}
}

func TestOIDCProviderDown(t *testing.T) {
	p := newFakeOIDC(t)
	p.down.Store(true)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	if n := p.hits.Load(); n != 0 {
		t.Errorf("the start asked the provider %d times", n)
	}
	b := s.browser()
	for range 5 {
		if _, loc := b.get("/oidc/login"); loc != "/login?sso=unavailable" {
			t.Errorf("provider down: %q", loc)
		}
	}
	if n := p.hits.Load(); n != 1 {
		t.Errorf("five sign-ins asked a provider that is down %d times", n)
	}
	if b.signedIn() || b.password("wrong horse") != http.StatusUnauthorized || b.password("correct horse") != http.StatusOK || !b.signedIn() {
		t.Error("the password does not work while the provider is down")
	}

	p.down.Store(false)
	s.api.oidc.failed = time.Now().Add(-oidcRetryAfter)
	later := s.browser()
	if loc := later.signIn(); loc != "/" || !later.signedIn() {
		t.Fatalf("provider back: %q", loc)
	}

	third := s.browser()
	u := third.toCallback("/")
	p.down.Store(true)
	if loc := third.callback(u); loc != "/login?sso=failed" || third.signedIn() {
		t.Errorf("provider down at the callback: %q", loc)
	}
	if !later.signedIn() || third.password("correct horse") != http.StatusOK {
		t.Error("an outage ended a session or the password login")
	}
	p.srv.Close()
	s.restart()
	if _, loc := s.browser().get("/oidc/login"); loc != "/login?sso=unavailable" || !later.signedIn() {
		t.Errorf("provider gone: %q", loc)
	}
	s.wantNoSecrets("outage")
}

func TestOIDCRefusesBadMetadata(t *testing.T) {
	for name, set := range map[string]func(claimSet){
		"another issuer":      func(m claimSet) { m["issuer"] = "https://evil.example" },
		"no token endpoint":   func(m claimSet) { delete(m, "token_endpoint") },
		"http token endpoint": func(m claimSet) { m["token_endpoint"] = "http://auth.example.com/token" },
		"http keys":           func(m claimSet) { m["jwks_uri"] = "http://auth.example.com/keys" },
		"http on loopback":    func(m claimSet) { m["token_endpoint"] = "http://127.0.0.1:9091/token" },
		"http UserInfo":       func(m claimSet) { m["userinfo_endpoint"] = "http://auth.example.com/userinfo" },
		"script as authorize": func(m claimSet) { m["authorization_endpoint"] = "javascript:alert(1)" },
	} {
		p := newFakeOIDC(t)
		p.metadata = set
		s := startOIDCServer(t, p.srv.URL, "group:admins")
		if _, loc := s.browser().get("/oidc/login"); loc != "/login?sso=unavailable" {
			t.Errorf("%s: %q", name, loc)
		}
	}

	var stolen atomic.Int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stolen.Add(1) }))
	defer evil.Close()
	p := newFakeOIDC(t)
	p.token = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL, http.StatusTemporaryRedirect)
	}
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	b := s.browser()
	s.wantRefused(b, "redirected token request", b.signIn(), "failed")
	if stolen.Load() != 0 {
		t.Error("the client secret followed a redirect")
	}
}

func TestOIDCSessionLifetime(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	b := s.browser()
	b.signIn()
	if left := time.Until(s.sessions()[0].Expires); left > 12*time.Hour || left < 12*time.Hour-time.Minute {
		t.Errorf("a new session lasts %s", left)
	}
	stream := httptest.NewRequest("GET", "/", nil)
	stream = stream.WithContext(context.WithValue(stream.Context(), sessionHashKey{}, s.sessions()[0].Hash))
	if !s.api.sessionLive(stream) {
		t.Error("a stream ends while the session lives")
	}
	age := func(d time.Duration) authSession {
		cfg, _ := s.api.loadAuth()
		cfg.OIDCSessions[0].Created = cfg.OIDCSessions[0].Created.Add(-d)
		cfg.OIDCSessions[0].Expires = cfg.OIDCSessions[0].Expires.Add(-d)
		if err := s.api.files.WriteJSON(authFile, cfg); err != nil {
			t.Fatal(err)
		}
		return cfg.OIDCSessions[0]
	}
	before := age(11 * time.Hour)
	if !b.signedIn() {
		t.Error("ended before 12 hours")
	}
	if got := s.sessions()[0]; !got.Expires.Equal(before.Expires) {
		t.Errorf("use renewed the session from %s to %s", before.Expires, got.Expires)
	}
	age(time.Hour)
	if b.signedIn() || s.api.sessionLive(stream) {
		t.Error("still signed in after 12 hours")
	}
}

func TestOIDCSettingsEndSessions(t *testing.T) {
	p := newFakeOIDC(t)
	for name, change := range map[string]func(*oidcServer){
		"removed from the allow list": func(s *oidcServer) { s.env["ARTEX_OIDC_ALLOW"] = "sub:someone-else" },
		"another client":              func(s *oidcServer) { s.env["ARTEX_OIDC_CLIENT_ID"] = "other" },
		"another issuer":              func(s *oidcServer) { s.env["ARTEX_OIDC_ISSUER"] = "https://other.example.com" },
		"turned off":                  func(s *oidcServer) { clear(s.env) },
	} {
		s := startOIDCServer(t, p.srv.URL, "group:dev,group:admins")
		sso, local := s.browser(), s.browser()
		sso.signIn()
		local.password("correct horse")
		env := map[string]string{}
		for k, v := range s.env {
			env[k] = v
		}
		s.restart()
		if !sso.signedIn() || !local.signedIn() {
			t.Fatalf("%s: a restart with the same settings ended a session", name)
		}
		change(s)
		s.restart()
		if sso.signedIn() || len(s.sessions()) != 1 {
			t.Errorf("%s: the session goes on", name)
		}
		if !local.signedIn() {
			t.Errorf("%s: the password session ended", name)
		}
		s.env = env
		s.restart()
		if sso.signedIn() {
			t.Errorf("%s: changing it back revived the session", name)
		}
	}

	// Another serve on the same directory can still let someone in whom this
	// one does not.
	s := startOIDCServer(t, p.srv.URL, "group:admins")
	b := s.browser()
	b.signIn()
	s.api.oidc.cfg.allow = []string{"sub:someone-else"}
	if b.signedIn() {
		t.Error("a session that the running settings do not allow works")
	}
}

func TestOIDCAndThePassword(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	b := s.browser()
	b.signIn()
	post := func(path, body string) int {
		res, err := b.client.Post(s.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := post("/api/auth/change-password", `{"current_password":"wrong horse","new_password":"battery staple"}`); code != http.StatusUnauthorized {
		t.Errorf("an SSO session changes the password without the old one: %d", code)
	}
	if code := post("/api/auth/logout", ""); code != http.StatusOK || b.signedIn() || len(s.sessions()) != 0 {
		t.Errorf("logout: %d", code)
	}
	b.signIn()
	if err := s.api.files.WriteJSON("mcp-config.json", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := SetWebPassword(s.dir, parsePassword(t, "battery staple")); err != nil {
		t.Fatal(err)
	}
	if b.signedIn() {
		t.Error("web-password left an SSO session")
	}

	u := b.toCallback("/")
	if err := s.api.files.Delete(authFile); err != nil {
		t.Fatal(err)
	}
	if loc := b.callback(u); loc != "/login?sso=failed" || b.signedIn() {
		t.Errorf("callback without a password: %q", loc)
	}
	if _, loc := b.get("/oidc/login"); loc != "/login" {
		t.Errorf("sign-in without a password: %q", loc)
	}
	if _, err := os.Stat(filepath.Join(s.dir, authFile)); !os.IsNotExist(err) {
		t.Errorf("a sign-in without a password wrote %s: %v", authFile, err)
	}
}

func TestOIDCWithADamagedLoginFile(t *testing.T) {
	p := newFakeOIDC(t)
	for name, content := range map[string]string{
		"empty": "", "cut": `{"password_hash":"$2a$`, "no hash": `{"sessions":[]}`, "another hash": `{"password_hash":"x"}`, "not an object": "[]",
	} {
		s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
		before, during := s.browser(), s.browser()
		before.signIn()
		u := during.toCallback("/")
		path := filepath.Join(s.dir, authFile)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if loc := during.callback(u); loc != "/login?sso=failed" || during.signedIn() || before.signedIn() {
			t.Errorf("%s: callback to %q, signed in %v, earlier session %v", name, loc, during.signedIn(), before.signedIn())
		}
		if _, loc := during.get("/oidc/login"); loc != "/login?sso=failed" {
			t.Errorf("%s: a new sign-in goes to %q", name, loc)
		}
		w := authDo(s.api.Handler(), "GET", "/api/auth/status", "")
		if !strings.Contains(w.Body.String(), `"initialized":true`) {
			t.Errorf("%s: the first setup is offered: %s", name, w.Body)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content {
			t.Errorf("%s: the file now holds %q, %v", name, got, err)
		}
	}
}

func TestOIDCOff(t *testing.T) {
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true), WithOIDC(nil))
	for _, path := range []string{"/oidc/login", "/oidc/callback?code=x&state=y", "/oidc/"} {
		w := httptest.NewRecorder()
		a.OIDCHandler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

func TestOIDCCookieOverHTTPS(t *testing.T) {
	p := newFakeOIDC(t)
	env := oidcEnv(t)
	env["ARTEX_OIDC_ISSUER"], env["ARTEX_OIDC_ALLOW"] = p.srv.URL, "sub:"+testOIDCSub
	cfg, err := ReadOIDCConfig(func(n string) string { return env[n] }, []string{"artex.example.com"}, tools.ExecConfig{})
	if err != nil {
		t.Fatal(err)
	}
	a := New(nil, nil, 1, 1, WithDataDir(t.TempDir()), WithAuthRequired(true), WithAllowedHosts([]string{"artex.example.com"}), WithOIDC(cfg))
	if err := a.files.WriteJSON(authFile, AuthConfig{PasswordHash: testHash(t, "correct horse")}); err != nil {
		t.Fatal(err)
	}
	a.oidc.http.Transport = p.srv.Client().Transport
	w := httptest.NewRecorder()
	a.OIDCHandler().ServeHTTP(w, httptest.NewRequest("GET", "/oidc/login", nil))
	start := w.Result()
	c := start.Cookies()
	if len(c) != 1 || !strings.HasPrefix(c[0].Name, "__Host-artex-oidc-") || !c[0].Secure || !c[0].HttpOnly || c[0].SameSite != http.SameSiteLaxMode || c[0].Path != "/" || c[0].Domain != "" || c[0].MaxAge != 600 {
		t.Fatalf("sign-in cookie: %+v", c)
	}
	authorize, err := (&http.Client{Transport: p.srv.Client().Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(start.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	authorize.Body.Close()
	loc := authorize.Header.Get("Location")
	if !strings.HasPrefix(loc, "https://artex.example.com/oidc/callback?") {
		t.Fatalf("the provider goes to %q", loc)
	}
	r := httptest.NewRequest("GET", strings.TrimPrefix(loc, "https://artex.example.com"), nil)
	r.AddCookie(c[0])
	w = httptest.NewRecorder()
	a.OIDCHandler().ServeHTTP(w, r)
	i := slices.IndexFunc(w.Result().Cookies(), func(c *http.Cookie) bool { return c.Name == sessionCookie })
	if i < 0 {
		t.Fatalf("no session: %q", w.Header().Get("Location"))
	}
	if c := w.Result().Cookies()[i]; !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge > 12*3600 {
		t.Errorf("session cookie: %+v", c)
	}
}

func oidcEnv(t *testing.T) map[string]string {
	return map[string]string{
		"ARTEX_OIDC_ISSUER":             "https://auth.example.com",
		"ARTEX_OIDC_CLIENT_ID":          testOIDCClient,
		"ARTEX_OIDC_CLIENT_SECRET_FILE": secretFile(t, testOIDCSecret),
		"ARTEX_OIDC_ALLOW":              "sub:x,group:Artex Admins",
		"ARTEX_PUBLIC_URL":              "https://artex.example.com/",
	}
}

func TestReadOIDCConfig(t *testing.T) {
	read := func(env map[string]string, ec tools.ExecConfig) (*OIDCConfig, error) {
		return ReadOIDCConfig(func(n string) string { return env[n] }, []string{"artex.example.com"}, ec)
	}
	if cfg, err := read(map[string]string{"ARTEX_PUBLIC_URL": "http://localhost:9400"}, tools.ExecConfig{}); cfg != nil || err != nil {
		t.Errorf("nothing set: %v, %v", cfg, err)
	}
	cfg, err := read(oidcEnv(t), tools.ExecConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RedirectURL != "https://artex.example.com/oidc/callback" || cfg.secret != testOIDCSecret || !slices.Equal(cfg.allow, []string{"sub:x", "group:Artex Admins"}) {
		t.Errorf("%+v", cfg)
	}
	for name, bad := range map[string][]string{
		"ARTEX_OIDC_ISSUER":             {"", "auth.example.com", "http://auth.example.com", "http://localhost:9091", "http://127.0.0.1:9091", "http://[::1]:9091", "ftp://localhost", "https://", "https://u:s3cret@auth.example.com", "https://auth.example.com?x", "https://auth.example.com/#x", "https://a b"},
		"ARTEX_PUBLIC_URL":              {"", "http://artex.example.com", "http://localhost:9400", "https://localhost", "https://other.example.com", "https://artex.example.com/ui", "https://artex.example.com?x", "//artex.example.com"},
		"ARTEX_OIDC_CLIENT_ID":          {"", " ", " artex-cc", "artex-cc\n"},
		"ARTEX_OIDC_ALLOW":              {"", " ", ",", "*", "sub:", "group:", "group: admins", "sub:*", "group:*", "group:admins-*", "sub:a,,sub:b", "admins", "email:owner@example.com", "Sub:a", "SUB:a", "sub:a\nb", "sub:a,admins"},
		"ARTEX_OIDC_CLIENT_SECRET_FILE": {"", "/nonexistent/secret", t.TempDir(), secretFile(t, ""), secretFile(t, "\n"), secretFile(t, " s3cret"), secretFile(t, "s3cret\nmore"), secretFile(t, "s3cret\x00"), secretFile(t, strings.Repeat("s3cret", 1000))},
	} {
		for _, v := range bad {
			env := oidcEnv(t)
			env[name] = v
			if _, err := read(env, tools.ExecConfig{}); err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("%s=%q: %v", name, v, err)
			}
		}
	}
	env := oidcEnv(t)
	env["ARTEX_OIDC_ALLOW"] = "group:*"
	if _, err := read(env, tools.ExecConfig{}); err == nil || !strings.Contains(err.Error(), "no wildcards") {
		t.Errorf("group:*: %v", err)
	}
	env = oidcEnv(t)
	if err := os.Chmod(env["ARTEX_OIDC_CLIENT_SECRET_FILE"], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := read(env, tools.ExecConfig{}); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a secret others can read: %v", err)
	}
}
