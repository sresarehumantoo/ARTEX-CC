package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// Settings of the OpenID Connect sign-in.
const (
	OIDCIssuerEnv     = "ARTEX_OIDC_ISSUER"
	oidcClientIDEnv   = "ARTEX_OIDC_CLIENT_ID"
	oidcSecretFileEnv = "ARTEX_OIDC_CLIENT_SECRET_FILE"
	oidcAllowEnv      = "ARTEX_OIDC_ALLOW"
	publicURLEnv      = "ARTEX_PUBLIC_URL"
)

const (
	oidcCallbackPath    = "/oidc/callback"
	oidcSessionLifetime = 12 * time.Hour
	oidcLoginWindow     = 10 * time.Minute
	oidcRequestTimeout  = 10 * time.Second
	// oidcRetryAfter keeps requests without a login from asking a provider that
	// is down again each time.
	oidcRetryAfter    = 5 * time.Second
	maxOIDCSecret     = 4 << 10
	maxOIDCSubject    = 255
	maxOIDCReturnPath = 512
	maxOIDCAnswer     = 1 << 20
	// maxOIDCFlows is how many sign-ins one browser can have under way, each
	// with a cookie of up to 1 KiB: many proxies allow 8 KiB of them.
	maxOIDCFlows = 4
	// Failed sign-ins in authAttemptWindow. Providers limit the token requests
	// of a client too, Authelia to 30 a minute and 100 an hour, and refuse
	// everyone's past that. Two full windows can follow each other at once.
	oidcAttemptsPerClient = 10
	oidcAttemptsGlobal    = 15
	// How long and for how many callbacks a repeat gets the same outcome.
	oidcShareFor    = 10 * time.Second
	maxOIDCOutcomes = 32

	allowSubject = "sub:"
	allowGroup   = "group:"
)

// OIDCConfig is the checked configuration of the sign-in provider.
type OIDCConfig struct {
	Issuer      string
	ClientID    string
	RedirectURL string
	SecretFile  string

	secret string
	allow  []string
}

// ReadOIDCConfig reads the sign-in provider's settings, nil when none is set.
// A part of them is an error, so that a typo cannot leave it off unnoticed.
func ReadOIDCConfig(getenv func(string) string, allowedHosts []string, ec tools.ExecConfig) (*OIDCConfig, error) {
	names := []string{OIDCIssuerEnv, oidcClientIDEnv, oidcSecretFileEnv, oidcAllowEnv}
	if !slices.ContainsFunc(names, func(n string) bool { return getenv(n) != "" }) {
		return nil, nil
	}
	for _, n := range append(names, publicURLEnv) {
		v := getenv(n)
		if strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("%s is empty: single sign-on needs %s and %s", n, strings.Join(names, ", "), publicURLEnv)
		}
		if strings.TrimSpace(v) != v || !printable(v) {
			return nil, fmt.Errorf("%s has spaces around it or control characters", n)
		}
	}
	cfg := &OIDCConfig{Issuer: getenv(OIDCIssuerEnv), ClientID: getenv(oidcClientIDEnv), SecretFile: getenv(oidcSecretFileEnv)}
	if _, err := parseOIDCURL(cfg.Issuer); err != nil {
		return nil, fmt.Errorf("%s %w", OIDCIssuerEnv, err)
	}
	public, err := parseOIDCURL(strings.TrimRight(getenv(publicURLEnv), "/"))
	if err != nil {
		return nil, fmt.Errorf("%s %w", publicURLEnv, err)
	}
	if public.Path != "" {
		return nil, fmt.Errorf("%s must have no path for single sign-on, since the web UI works only at the root of its host", publicURLEnv)
	}
	// Allowed hosts also turn login on and make the session cookie Secure.
	if !HostAllowed(public.Host, allowedHosts) {
		return nil, fmt.Errorf("the host of %s, %s, is not an allowed host: add it to ARTEX_ALLOWED_HOSTS or --allowed-host", publicURLEnv, public.Host)
	}
	cfg.RedirectURL = public.String() + oidcCallbackPath
	if cfg.allow, err = parseOIDCAllow(getenv(oidcAllowEnv)); err != nil {
		return nil, fmt.Errorf("%s: %w", oidcAllowEnv, err)
	}
	err = readPrivateFile(cfg.SecretFile, ec, func(r io.Reader) error {
		cfg.secret, err = readOIDCSecret(r)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", oidcSecretFileEnv, err)
	}
	return cfg, nil
}

// parseOIDCURL accepts only https, on loopback too: agents' commands can listen
// there, and could pose as the provider or take the redirect back. Its errors
// do not quote the URL, which could hold a password.
func parseOIDCURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") {
		return nil, errors.New("must be a URL such as https://auth.example.com, without a login, a query or a fragment")
	}
	if u.Scheme != "https" {
		return nil, errors.New("must be an https URL, also for localhost")
	}
	return u, nil
}

func parseOIDCAllow(s string) ([]string, error) {
	entries := strings.Split(s, ",")
	for i, e := range entries {
		e = strings.TrimSpace(e)
		value, ok := strings.CutPrefix(e, allowSubject)
		if !ok {
			value, ok = strings.CutPrefix(e, allowGroup)
		}
		if strings.Contains(value, "*") {
			return nil, fmt.Errorf("entry %d, %q: there are no wildcards, so list each subject or group by its name", i+1, e)
		}
		if !ok || value == "" || strings.TrimSpace(value) != value || !printable(value) {
			return nil, fmt.Errorf("entry %d, %q, is not %sSUBJECT or %sNAME; separate entries with one comma", i+1, e, allowSubject, allowGroup)
		}
		entries[i] = e
	}
	return entries, nil
}

func readOIDCSecret(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxOIDCSecret+1))
	if err != nil {
		return "", err
	}
	s := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if s == "" || len(data) > maxOIDCSecret || strings.TrimSpace(s) != s || !printable(s) {
		return "", errors.New("the client secret must be one line of text without spaces around it")
	}
	return s, nil
}

func printable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// oidcLogin says who started a session through the provider and which entry of
// the allow list let them in.
type oidcLogin struct {
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
	Subject  string `json:"subject"`
	Entry    string `json:"entry"`
}

// WithOIDC turns on sign-in through the provider cfg describes, unless nil.
func WithOIDC(cfg *OIDCConfig) Option {
	return func(a *API) {
		if cfg == nil {
			return
		}
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		a.oidc = &oidcClient{
			cfg: cfg,
			key: key,
			http: &http.Client{
				Transport: shortAnswers{http.DefaultTransport},
				Timeout:   oidcRequestTimeout,
				// A redirect could take the client secret or a code elsewhere.
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			},
			attempts: attemptLimiter{perKey: oidcAttemptsPerClient, global: oidcAttemptsGlobal},
			warnings: attemptLimiter{perKey: oidcAttemptsPerClient, global: oidcAttemptsGlobal},
			outcomes: map[[sha256.Size]byte]*oidcOutcome{},
			shareFor: oidcShareFor,
		}
	}
}

// shortAnswers cuts answers after maxOIDCAnswer, which the library would read
// in full.
type shortAnswers struct{ http.RoundTripper }

func (t shortAnswers) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.RoundTripper.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	res.Body = struct {
		io.Reader
		io.Closer
	}{io.LimitReader(res.Body, maxOIDCAnswer), res.Body}
	return res, nil
}

// warn logs a failure that anyone can cause without a login, up to a limit.
func (c *oidcClient) warn(r *http.Request, err error) {
	if c.warnings.take(clientAttemptKey(r)) == 0 {
		logOIDCFailure(c.cfg.Issuer, err)
	}
}

// logOIDCFailure cuts err, since it can quote a whole page of the provider's.
func logOIDCFailure(issuer string, err error) {
	slog.Warn("single sign-on failed", "issuer", issuer, "err", fmt.Sprintf("%.300s", err))
}

// admits reports whether the current settings would still let l in.
func (c *oidcClient) admits(l oidcLogin) bool {
	return c != nil && l.Issuer == c.cfg.Issuer && l.ClientID == c.cfg.ClientID && slices.Contains(c.cfg.allow, l.Entry)
}

// EndStaleOIDCSessions ends the sessions of people whom the current settings
// no longer let in. requestSession refuses them too, but they must not come
// back with a later change of the settings.
func (a *API) EndStaleOIDCSessions() error {
	defer a.lockAuth()()
	cfg, ok := a.loadAuth()
	if !ok {
		return nil
	}
	n := len(cfg.OIDCSessions)
	cfg.OIDCSessions = slices.DeleteFunc(cfg.OIDCSessions, func(s authSession) bool { return s.OIDC == nil || !a.oidc.admits(*s.OIDC) })
	if len(cfg.OIDCSessions) == n {
		return nil
	}
	slog.Info("ended web UI sessions that the single sign-on settings no longer allow", "count", n-len(cfg.OIDCSessions))
	return a.files.WriteJSON(authFile, cfg)
}

type oidcClient struct {
	cfg  *OIDCConfig
	key  []byte // signs the cookies of sign-ins under way
	http *http.Client

	attempts, warnings attemptLimiter

	outcomesMu sync.Mutex
	outcomes   map[[sha256.Size]byte]*oidcOutcome
	shareFor   time.Duration

	mu       sync.Mutex
	provider *oidcProvider
	failed   time.Time
}

type oidcProvider struct {
	*oidc.Provider
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

var errOIDCUnavailable = errors.New("the provider did not answer a moment ago")

// connect returns the provider, which it looks up on first use, so that serve
// starts without it. One that failed is not asked again for oidcRetryAfter.
func (c *oidcClient) connect(ctx context.Context) (*oidcProvider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.provider != nil {
		return c.provider, nil
	}
	if time.Since(c.failed) < oidcRetryAfter {
		return nil, errOIDCUnavailable
	}
	// Not canceled with the request: a client that leaves would count as an
	// outage for everyone else.
	p, err := c.discover(oidc.ClientContext(context.WithoutCancel(ctx), c.http))
	if err != nil {
		c.failed = time.Now()
		return nil, err
	}
	c.provider = p
	return p, nil
}

func (c *oidcClient) discover(ctx context.Context) (*oidcProvider, error) {
	p, err := oidc.NewProvider(ctx, c.cfg.Issuer)
	if err != nil {
		return nil, err
	}
	var metadata struct {
		KeysURL     string   `json:"jwks_uri"`
		AuthMethods []string `json:"token_endpoint_auth_methods_supported"`
	}
	if err := p.Claims(&metadata); err != nil {
		return nil, err
	}
	endpoints := map[string]string{"authorization": p.Endpoint().AuthURL, "token": p.Endpoint().TokenURL, "key": metadata.KeysURL}
	scopes := []string{oidc.ScopeOpenID}
	if slices.ContainsFunc(c.cfg.allow, func(e string) bool { return strings.HasPrefix(e, allowGroup) }) {
		endpoints["UserInfo"] = p.UserInfoEndpoint()
		scopes = append(scopes, "groups")
	}
	for name, endpoint := range endpoints {
		if u, err := url.Parse(endpoint); err != nil || u.Host == "" || u.Scheme != "https" {
			return nil, fmt.Errorf("the provider's %s endpoint is missing or not https", name)
		}
	}
	// Left to itself, the library tries both ways, which sends a code twice
	// and reports the second error.
	endpoint := p.Endpoint()
	endpoint.AuthStyle = oauth2.AuthStyleInHeader
	if len(metadata.AuthMethods) > 0 && !slices.Contains(metadata.AuthMethods, "client_secret_basic") {
		endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	return &oidcProvider{
		Provider: p,
		oauth:    &oauth2.Config{ClientID: c.cfg.ClientID, ClientSecret: c.cfg.secret, Endpoint: endpoint, RedirectURL: c.cfg.RedirectURL, Scopes: scopes},
		verifier: p.Verifier(&oidc.Config{ClientID: c.cfg.ClientID}),
	}, nil
}

// oidcFlow is a sign-in under way. It is kept in a cookie named after its
// state, which ties it to the browser that started it, lets several tabs sign
// in, and leaves nothing on the server to fill up.
type oidcFlow struct {
	Nonce    string    `json:"nonce"`
	Verifier string    `json:"verifier"`
	Next     string    `json:"next"`
	Started  time.Time `json:"started"`
}

// The prefix makes browsers refuse the cookie from any other host.
const oidcFlowCookie = "__Host-artex-oidc-"

func flowCookie(state, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     oidcFlowCookie + state,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode, // Strict would not be sent when the provider redirects back
	}
}

func (c *oidcClient) signFlow(state, data string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(state + "." + data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (c *oidcClient) writeFlow(state string, flow oidcFlow) (*http.Cookie, error) {
	data, err := json.Marshal(flow)
	if err != nil {
		return nil, err
	}
	value := base64.RawURLEncoding.EncodeToString(data)
	return flowCookie(state, value+"."+c.signFlow(state, value), int(oidcLoginWindow.Seconds())), nil
}

// readFlow returns the sign-in with state that this browser started here in
// the last oidcLoginWindow.
func (c *oidcClient) readFlow(r *http.Request, state string) (flow oidcFlow, ok bool) {
	cookie, err := r.Cookie(oidcFlowCookie + state)
	if err != nil {
		return flow, false
	}
	value, sig, _ := strings.Cut(cookie.Value, ".")
	if !hmac.Equal([]byte(sig), []byte(c.signFlow(state, value))) {
		return flow, false
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || json.Unmarshal(data, &flow) != nil {
		return flow, false
	}
	return flow, time.Since(flow.Started) < oidcLoginWindow
}

// OIDCHandler serves the sign-in through the provider, outside /api/: the
// browser marks the redirect back from the provider as coming from another
// site, which the API refuses.
func (a *API) OIDCHandler() http.Handler {
	mux := http.NewServeMux()
	if a.oidc != nil {
		mux.HandleFunc("GET /oidc/login", a.handleOIDCLogin)
		mux.HandleFunc("GET "+oidcCallbackPath, a.handleOIDCCallback)
	}
	return mux
}

func (a *API) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	next := returnPath(r.URL.Query().Get("next"))
	// Another site must not start a sign-in. A proxy's own login page is one
	// too when it sends the browser back here, so this asks for another click.
	if crossSite(r) {
		toLoginPage(w, r, "", next)
		return
	}
	// Without a password there is nothing to fall back on when the provider is
	// down; the login page leads to the first setup.
	if cfg, err := a.readAuth(); err != nil {
		a.oidc.warn(r, err)
		toLoginPage(w, r, "failed", next)
		return
	} else if cfg.PasswordHash == "" {
		toLoginPage(w, r, "", next)
		return
	}
	p, err := a.oidc.connect(r.Context())
	if err != nil {
		a.oidc.warn(r, fmt.Errorf("the provider cannot be used: %w", err))
		toLoginPage(w, r, "unavailable", next)
		return
	}
	// Browsers send the oldest first.
	var earlier []string
	for _, c := range r.Cookies() {
		if state, ok := strings.CutPrefix(c.Name, oidcFlowCookie); ok {
			earlier = append(earlier, state)
		}
	}
	for i := range len(earlier) - maxOIDCFlows + 1 {
		http.SetCookie(w, flowCookie(earlier[i], "", -1))
	}
	state := rand.Text()
	flow := oidcFlow{Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(), Next: next, Started: time.Now()}
	cookie, err := a.oidc.writeFlow(state, flow)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, cookie)
	http.Redirect(w, r, p.oauth.AuthCodeURL(state, oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier)), http.StatusFound)
}

func (a *API) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	state := q.Get("state")
	flow, ok := a.oidc.readFlow(r, state)
	if !ok {
		a.oidc.warn(r, errors.New("this browser did not start the sign-in, or started it too long ago"))
		toLoginPage(w, r, "failed", "/")
		return
	}
	http.SetCookie(w, flowCookie(state, "", -1))
	if q.Get("error") == "access_denied" {
		toLoginPage(w, r, "canceled", flow.Next)
		return
	}
	out, first := a.oidc.outcome(r, state)
	switch {
	case out == nil:
		toLoginPage(w, r, "limited", flow.Next)
		return
	case first:
		// Not canceled with the request: the code works only once, so a
		// repeat could not do better.
		a.finishOIDC(context.WithoutCancel(r.Context()), clientAttemptKey(r), q, flow, out)
	default:
		select {
		case <-out.done:
		case <-r.Context().Done():
			return
		}
	}
	if out.failure != "" {
		toLoginPage(w, r, out.failure, flow.Next)
		return
	}
	cfg, _ := a.loadAuth()
	if _, ok := a.tokenSession(out.token, cfg, time.Now()); !ok {
		toLoginPage(w, r, "", flow.Next)
		return
	}
	a.setSessionCookie(w, r, out.token, out.expires)
	http.Redirect(w, r, flow.Next, http.StatusFound)
}

// oidcOutcome is what came of one callback. A browser can send the same one
// again while the first is under way, as Firefox does from Authelia's portal,
// and drops the answer to the first. The code works only once, so both get
// the same outcome.
type oidcOutcome struct {
	key     [sha256.Size]byte
	done    chan struct{} // closed once the rest is set
	failure string        // a reason for the login page, empty when signed in
	token   string
	expires time.Time
}

// outcome returns the outcome of this very callback, with the same query and
// cookie, and whether the caller has to bring it about with finishOIDC. It is
// nil when too many sign-ins failed. Past maxOIDCOutcomes it is not shared.
func (c *oidcClient) outcome(r *http.Request, state string) (out *oidcOutcome, first bool) {
	cookie, err := r.Cookie(oidcFlowCookie + state)
	if err != nil {
		return nil, false
	}
	key := sha256.Sum256([]byte(r.URL.RawQuery + "\n" + cookie.Value))
	c.outcomesMu.Lock()
	defer c.outcomesMu.Unlock()
	if out, ok := c.outcomes[key]; ok {
		return out, false
	}
	if c.attempts.take(clientAttemptKey(r)) > 0 {
		return nil, false
	}
	out = &oidcOutcome{key: key, done: make(chan struct{}), failure: "failed"}
	if len(c.outcomes) < maxOIDCOutcomes {
		c.outcomes[key] = out
	}
	return out, true
}

// settle hands out to those who wait, and to repeats for a few seconds more.
func (c *oidcClient) settle(out *oidcOutcome) {
	close(out.done)
	time.AfterFunc(c.shareFor, func() {
		c.outcomesMu.Lock()
		defer c.outcomesMu.Unlock()
		if c.outcomes[out.key] == out {
			delete(c.outcomes, out.key)
		}
	})
}

// finishOIDC exchanges the code and starts the session.
func (a *API) finishOIDC(ctx context.Context, client string, q url.Values, flow oidcFlow, out *oidcOutcome) {
	defer a.oidc.settle(out)
	login, err := a.oidc.finish(ctx, q, flow)
	if outside := (notAllowedError{}); errors.As(err, &outside) {
		outside.log()
		out.failure = "refused"
		return
	}
	if err != nil {
		logOIDCFailure(a.oidc.cfg.Issuer, err)
		return
	}
	defer a.lockAuth()()
	cfg, err := a.readAuth()
	if err == nil && cfg.PasswordHash == "" {
		err = errors.New("the web UI has no password yet")
	}
	// Going on would replace the file, and the password in it, with a session.
	if err == nil {
		out.token, out.expires, err = a.addSession(cfg, &login)
	}
	if err != nil {
		logOIDCFailure(a.oidc.cfg.Issuer, err)
		return
	}
	out.failure = ""
	a.oidc.attempts.refund(client)
	slog.Info("signed in to the web UI through the provider", "subject", login.Subject, "entry", login.Entry)
}

// toLoginPage shows the login page, which has a text for each reason and leads
// to next, from returnPath, after the login.
func toLoginPage(w http.ResponseWriter, r *http.Request, reason, next string) {
	q := url.Values{}
	if reason != "" {
		q.Set("sso", reason)
	}
	if next != "/" {
		q.Set("next", next)
	}
	u := url.URL{Path: "/login", RawQuery: q.Encode()}
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// returnPath is next when it is a path of this server, else the start page.
// Browsers read a backslash as a slash and drop tabs and line breaks.
func returnPath(next string) string {
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || len(next) > maxOIDCReturnPath ||
		!strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, `\`) || !printable(next) {
		return "/"
	}
	return next
}

type notAllowedError struct {
	subject string
	groups  []string
}

func (notAllowedError) Error() string { return "not on the allow list" }

// log names the entries that would let the user in. A name that is not one
// whole entry, such as one with a comma, is left out: pasted into the list it
// could add another.
func (e notAllowedError) log() {
	var entries []string
	candidates := []string{allowSubject + e.subject}
	for _, g := range e.groups {
		candidates = append(candidates, allowGroup+g)
	}
	for _, c := range candidates {
		if parsed, err := parseOIDCAllow(c); err == nil && len(parsed) == 1 && parsed[0] == c {
			entries = append(entries, strconv.Quote(c))
		}
	}
	slog.Warn("single sign-on refused: the user is not on the allow list; to let them in, add one of the entries to "+oidcAllowEnv+" and restart", "subject", strconv.Quote(e.subject), "entries", fmt.Sprintf("%.2000s", strings.Join(entries, " ")))
}

// finish turns the provider's answer into the login it proves. Its errors hold
// no code, token or secret.
func (c *oidcClient) finish(ctx context.Context, q url.Values, flow oidcFlow) (oidcLogin, error) {
	if iss := q.Get("iss"); iss != "" && iss != c.cfg.Issuer {
		return oidcLogin{}, fmt.Errorf("the answer names another issuer, %.100q", iss)
	}
	if e := q.Get("error"); e != "" {
		return oidcLogin{}, fmt.Errorf("the provider answered with the error %.100q", e)
	}
	if q.Get("code") == "" {
		return oidcLogin{}, errors.New("the provider's answer has no code")
	}
	p, err := c.connect(ctx)
	if err != nil {
		return oidcLogin{}, err
	}
	ctx = oidc.ClientContext(ctx, c.http)
	token, err := p.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		return oidcLogin{}, withoutBody("the token request failed", err)
	}
	raw, _ := token.Extra("id_token").(string)
	if raw == "" {
		return oidcLogin{}, errors.New("the provider sent no ID token")
	}
	id, err := p.verifier.Verify(ctx, raw)
	if err != nil {
		return oidcLogin{}, err
	}
	var claims struct {
		AuthorizedParty string `json:"azp"`
	}
	if err := id.Claims(&claims); err != nil {
		return oidcLogin{}, errors.New("the ID token cannot be read")
	}
	switch {
	case subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(flow.Nonce)) != 1:
		return oidcLogin{}, errors.New("the ID token is not from this sign-in: its nonce differs")
	case claims.AuthorizedParty != "" && claims.AuthorizedParty != c.cfg.ClientID, len(id.Audience) > 1 && claims.AuthorizedParty == "":
		return oidcLogin{}, errors.New("the ID token was issued to another client")
	case id.Subject == "" || len(id.Subject) > maxOIDCSubject:
		return oidcLogin{}, errors.New("the ID token has no usable subject")
	}
	login := oidcLogin{Issuer: c.cfg.Issuer, ClientID: c.cfg.ClientID, Subject: id.Subject, Entry: allowSubject + id.Subject}
	if c.admits(login) {
		return login, nil
	}
	if !slices.ContainsFunc(c.cfg.allow, func(e string) bool { return strings.HasPrefix(e, allowGroup) }) {
		return oidcLogin{}, notAllowedError{subject: id.Subject}
	}
	groups, err := p.groups(ctx, id, token)
	if err != nil {
		return oidcLogin{}, err
	}
	for _, g := range groups {
		if login.Entry = allowGroup + g; c.admits(login) {
			return login, nil
		}
	}
	return oidcLogin{}, notAllowedError{subject: id.Subject, groups: groups}
}

// groups returns the user's groups from the ID token, or from UserInfo, where
// Authelia puts them. A user without the claim is in none.
func (p *oidcProvider) groups(ctx context.Context, id *oidc.IDToken, token *oauth2.Token) ([]string, error) {
	// A map, since a struct field would take a claim named Groups as well.
	var claims map[string]json.RawMessage
	if err := id.Claims(&claims); err != nil {
		return nil, errors.New("the ID token cannot be read")
	}
	if claims["groups"] == nil {
		info, err := p.UserInfo(ctx, oauth2.StaticTokenSource(token))
		if err != nil {
			return nil, withoutBody("the UserInfo request failed", err)
		}
		if info.Subject != id.Subject {
			return nil, errors.New("UserInfo is about another user than the ID token")
		}
		if err := info.Claims(&claims); err != nil {
			return nil, errors.New("UserInfo cannot be read")
		}
	}
	if claims["groups"] == nil {
		return nil, nil
	}
	var groups []string
	if err := json.Unmarshal(claims["groups"], &groups); err != nil {
		return nil, errors.New("the groups claim is not a list of names")
	}
	return groups, nil
}

// withoutBody describes err without the response body that the libraries
// quote, which could repeat what was sent.
func withoutBody(what string, err error) error {
	var answer *oauth2.RetrieveError
	var failed *url.Error
	switch {
	case errors.As(err, &answer) && answer.Response != nil:
		return fmt.Errorf("%s: %s %q", what, answer.Response.Status, answer.ErrorCode)
	case errors.As(err, &failed):
		return fmt.Errorf("%s: %w", what, failed.Err)
	}
	return errors.New(what + ": the provider's answer was not what was expected")
}
