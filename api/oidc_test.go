package api

import (
	"bytes"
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
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*s.handler.Load()).ServeHTTP(w, r) }))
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
	cfg, err := ReadOIDCConfig(func(n string) string { return s.env[n] }, nil, tools.ExecConfig{})
	if err != nil {
		s.t.Fatal(err)
	}
	s.api = New(nil, nil, 1, 1, WithDataDir(s.dir), WithAuthRequired(true), WithOIDC(cfg))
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
	return cfg.Sessions
}

// browser keeps cookies and follows redirects one at a time.
type browser struct {
	t      *testing.T
	s      *oidcServer
	client *http.Client
}

func (s *oidcServer) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: s.t, s: s, client: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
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
		if b.cookie("artex-oidc") != "" {
			t.Error("the sign-in cookie is still there")
		}
		s.wantNoSecrets(allow)
		if s.browser().signedIn() {
			t.Error("another browser is signed in")
		}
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
		if c.reason == "refused" && !strings.Contains(s.logs.String(), "entry=sub:") {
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
		"provider error": func(q url.Values) { q.Set("error", "access_denied") },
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
	flow := b.cookie("artex-oidc")
	if loc := b.callback(u); loc != "/" {
		t.Fatalf("sign-in: %q", loc)
	}
	if loc := b.callback(u); loc != "/login?sso=failed" {
		t.Errorf("the same callback again: %q", loc)
	}
	thief := s.browser()
	base, _ := url.Parse(s.URL)
	thief.client.Jar.SetCookies(base, []*http.Cookie{{Name: "artex-oidc", Value: flow}})
	if loc := thief.callback(u); loc != "/login?sso=failed" || thief.signedIn() {
		t.Errorf("a code used twice, with the cookie: %q", loc)
	}
	for _, v := range []string{"x", b64([]byte("{}")), b64([]byte(`{"state":"","nonce":"","verifier":""}`))} {
		b := s.browser()
		b.client.Jar.SetCookies(base, []*http.Cookie{{Name: "artex-oidc", Value: v}})
		if loc := b.callback(s.URL + "/oidc/callback?code=x&state="); loc != "/login?sso=failed" || b.signedIn() {
			t.Errorf("cookie %q: %q", v, loc)
		}
	}
}

func TestOIDCReturnPath(t *testing.T) {
	p := newFakeOIDC(t)
	s := startOIDCServer(t, p.srv.URL, "sub:"+testOIDCSub)
	for next, want := range map[string]string{
		"/graph?node=1&x=%2F":              "/graph?node=1&x=%2F",
		"":                                 "/",
		"graph":                            "/",
		"//evil.example":                   "/",
		"///evil.example":                  "/",
		`/\evil.example`:                   "/",
		`\\evil.example`:                   "/",
		"/\t/evil.example":                 "/",
		"/\n/evil.example":                 "/",
		"https://evil.example/":            "/",
		"https:evil.example":               "/",
		"javascript:alert(1)":              "/",
		"/%2f/evil.example":                "/%2f/evil.example",
		"/a/..//evil.example":              "/evil.example",
		"/" + strings.Repeat("x", 1<<10):   "/",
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
	// The cookie is the client's, so its path is checked as well.
	b := s.browser()
	u := b.toCallback("/")
	data, _ := base64.RawURLEncoding.DecodeString(b.cookie("artex-oidc"))
	base, _ := url.Parse(s.URL)
	b.client.Jar.SetCookies(base, []*http.Cookie{{Name: "artex-oidc", Path: "/", Value: b64(bytes.Replace(data, []byte(`"next":"/"`), []byte(`"next":"//evil.example"`), 1))}})
	if loc := b.callback(u); loc != "/" || !b.signedIn() {
		t.Errorf("a path changed in the cookie: %q", loc)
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
		if code, _ := s.browser().get("/oidc/login", "Sec-Fetch-Site", site); code != http.StatusForbidden {
			t.Errorf("a sign-in started from a %s page: %d", site, code)
		}
		b := s.browser()
		if code, loc := b.get(b.toCallback("/"), "Sec-Fetch-Site", site); code != http.StatusFound || loc != "/" {
			t.Errorf("%s callback: %d to %q", site, code, loc)
		}
		if code, _ := b.get("/api/mcp/servers", "Sec-Fetch-Site", site); code != http.StatusForbidden {
			t.Errorf("%s API read with an SSO session: %d", site, code)
		}
	}
	res, err := http.Post(s.URL+"/oidc/callback?code=x&state=y", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST callback: %d", res.StatusCode)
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
	age := func(d time.Duration) authSession {
		cfg, _ := s.api.loadAuth()
		cfg.Sessions[0].Created = cfg.Sessions[0].Created.Add(-d)
		cfg.Sessions[0].Expires = cfg.Sessions[0].Expires.Add(-d)
		if err := s.api.files.WriteJSON(authFile, cfg); err != nil {
			t.Fatal(err)
		}
		return cfg.Sessions[0]
	}
	before := age(11 * time.Hour)
	if !b.signedIn() {
		t.Error("ended before 12 hours")
	}
	if got := s.sessions()[0]; !got.Expires.Equal(before.Expires) {
		t.Errorf("use renewed the session from %s to %s", before.Expires, got.Expires)
	}
	age(time.Hour)
	if b.signedIn() {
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
	w := httptest.NewRecorder()
	a.OIDCHandler().ServeHTTP(w, httptest.NewRequest("GET", "/oidc/login", nil))
	start := w.Result()
	c := start.Cookies()
	if len(c) != 1 || c[0].Name != "__Host-artex-oidc" || !c[0].Secure || !c[0].HttpOnly || c[0].SameSite != http.SameSiteLaxMode || c[0].Path != "/" || c[0].Domain != "" || c[0].MaxAge != 600 {
		t.Fatalf("sign-in cookie: %+v", c)
	}
	authorize, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(start.Header.Get("Location"))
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
	for _, u := range []string{"http://localhost:9400", "http://127.0.0.1:9400", "http://[::1]:9400"} {
		env := oidcEnv(t)
		env["ARTEX_PUBLIC_URL"], env["ARTEX_OIDC_ISSUER"] = u, u
		if _, err := read(env, tools.ExecConfig{}); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}

	for name, bad := range map[string][]string{
		"ARTEX_OIDC_ISSUER":             {"", "auth.example.com", "http://auth.example.com", "http://127.0.0.1.example.com", "ftp://localhost", "https://", "https://u:s3cret@auth.example.com", "https://auth.example.com?x", "https://auth.example.com/#x", "https://a b"},
		"ARTEX_PUBLIC_URL":              {"", "http://artex.example.com", "https://other.example.com", "https://artex.example.com/ui", "https://artex.example.com?x", "//artex.example.com"},
		"ARTEX_OIDC_CLIENT_ID":          {"", " ", " artex-cc", "artex-cc\n"},
		"ARTEX_OIDC_ALLOW":              {"", " ", ",", "*", "sub:", "group:", "group: admins", "sub:*,", "sub:a,,sub:b", "admins", "email:owner@example.com", "Sub:a", "SUB:a", "sub:a\nb", "sub:a,admins"},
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
	if err := os.Chmod(env["ARTEX_OIDC_CLIENT_SECRET_FILE"], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := read(env, tools.ExecConfig{}); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a secret others can read: %v", err)
	}
}
