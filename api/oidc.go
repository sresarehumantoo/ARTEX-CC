package api

import (
	"context"
	"crypto/rand"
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
	maxOIDCReturnPath = 1 << 10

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
	if _, err := checkOIDCURL(cfg.Issuer); err != nil {
		return nil, fmt.Errorf("%s %w", OIDCIssuerEnv, err)
	}
	public, err := checkOIDCURL(strings.TrimRight(getenv(publicURLEnv), "/"))
	if err != nil {
		return nil, fmt.Errorf("%s %w", publicURLEnv, err)
	}
	if public.Path != "" {
		return nil, fmt.Errorf("%s must have no path for single sign-on, since the web UI works only at the root of its host", publicURLEnv)
	}
	// Allowed hosts also make the session cookie Secure.
	if !isLoopbackURL(public) && !HostAllowed(public.Host, allowedHosts) {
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

// checkOIDCURL accepts an https URL, and http on loopback for local use. Its
// errors do not quote the URL, which could hold a password.
func checkOIDCURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") {
		return nil, errors.New("must be a URL such as https://auth.example.com, without a login, a query or a fragment")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !isLoopbackURL(u)) {
		return nil, errors.New("must be an https URL; http works only for localhost and loopback addresses")
	}
	return u, nil
}

func isLoopbackURL(u *url.URL) bool { return LoopbackHost(&http.Request{Host: u.Host}) }

func parseOIDCAllow(s string) ([]string, error) {
	entries := strings.Split(s, ",")
	for i, e := range entries {
		e = strings.TrimSpace(e)
		value, ok := strings.CutPrefix(e, allowSubject)
		if !ok {
			value, ok = strings.CutPrefix(e, allowGroup)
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
		if cfg != nil {
			a.oidc = &oidcClient{cfg: cfg, http: &http.Client{
				Timeout: oidcRequestTimeout,
				// A redirect could take the client secret or a code elsewhere.
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}}
		}
	}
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
	n := len(cfg.Sessions)
	cfg.Sessions = slices.DeleteFunc(cfg.Sessions, func(s authSession) bool { return s.OIDC != nil && !a.oidc.admits(*s.OIDC) })
	if len(cfg.Sessions) == n {
		return nil
	}
	slog.Info("ended web UI sessions that the single sign-on settings no longer allow", "count", n-len(cfg.Sessions))
	return a.files.WriteJSON(authFile, cfg)
}

type oidcClient struct {
	cfg  *OIDCConfig
	http *http.Client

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
		return nil, fmt.Errorf("%.300s", err) // it can quote a whole error page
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
		if u, err := url.Parse(endpoint); err != nil || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || !isLoopbackURL(u)) {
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

// oidcFlow is a sign-in under way. It is kept in a cookie, which ties it to
// the browser that started it and leaves nothing on the server to fill up.
type oidcFlow struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Next     string `json:"next"`
}

// flowCookie is the cookie for value. Over https the __Host- prefix keeps
// other hosts of the domain from setting it.
func (c *oidcClient) flowCookie(value string, maxAge int) *http.Cookie {
	cookie := &http.Cookie{ //nolint:gosec // Secure is off only for a loopback http address
		Name:     "artex-oidc",
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode, // Strict would not be sent when the provider redirects back
	}
	if strings.HasPrefix(c.cfg.RedirectURL, "https:") {
		cookie.Name, cookie.Secure = "__Host-"+cookie.Name, true
	}
	return cookie
}

// OIDCHandler serves the sign-in through the provider, outside /api/: the
// browser marks the redirect back from the provider as coming from another
// site, which the API refuses.
func (a *API) OIDCHandler() http.Handler {
	mux := http.NewServeMux()
	if a.oidc != nil {
		mux.Handle("GET /oidc/login", sameOriginOnly(a.allowedHosts, http.HandlerFunc(a.handleOIDCLogin)))
		mux.HandleFunc("GET "+oidcCallbackPath, a.handleOIDCCallback)
	}
	return mux
}

func (a *API) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// Without a password there is nothing to fall back on when the provider is
	// down; the login page leads to the first setup.
	if cfg, err := a.readAuth(); err != nil {
		slog.Error("single sign-on failed", "err", err)
		oidcFailed(w, r, "failed")
		return
	} else if cfg.PasswordHash == "" {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	p, err := a.oidc.connect(r.Context())
	if err != nil {
		slog.Warn("single sign-on: the provider cannot be used", "issuer", a.oidc.cfg.Issuer, "err", err)
		oidcFailed(w, r, "unavailable")
		return
	}
	flow := oidcFlow{State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(), Next: returnPath(r.URL.Query().Get("next"))}
	data, err := json.Marshal(flow)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, a.oidc.flowCookie(base64.RawURLEncoding.EncodeToString(data), int(oidcLoginWindow.Seconds())))
	http.Redirect(w, r, p.oauth.AuthCodeURL(flow.State, oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier)), http.StatusFound)
}

func (a *API) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	flow, ok := a.oidc.readFlow(r)
	http.SetCookie(w, a.oidc.flowCookie("", -1))
	q := r.URL.Query()
	if !ok || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(flow.State)) != 1 {
		slog.Warn("single sign-on refused: this browser did not start the sign-in, or started it too long ago")
		oidcFailed(w, r, "failed")
		return
	}
	login, err := a.oidc.finish(r.Context(), q, flow)
	var outside notAllowedError
	switch {
	case errors.As(err, &outside):
		slog.Warn("single sign-on refused: the user is not on the allow list; to let them in, add the entry to "+oidcAllowEnv+" and restart", "entry", allowSubject+outside.subject, "groups", outside.groups)
		oidcFailed(w, r, "refused")
		return
	case err != nil:
		slog.Warn("single sign-on failed", "issuer", a.oidc.cfg.Issuer, "err", err)
		oidcFailed(w, r, "failed")
		return
	}
	defer a.lockAuth()()
	cfg, err := a.readAuth()
	if err == nil && cfg.PasswordHash == "" {
		err = errors.New("the web UI has no password yet")
	}
	// Going on would replace the file, and the password in it, with a session.
	if err != nil {
		slog.Error("single sign-on failed", "err", err)
		oidcFailed(w, r, "failed")
		return
	}
	if err := a.startSession(w, r, cfg, &login); err != nil {
		slog.Error("single sign-on: starting the session failed", "err", err)
		oidcFailed(w, r, "failed")
		return
	}
	slog.Info("signed in to the web UI through the provider", "subject", login.Subject, "entry", login.Entry)
	http.Redirect(w, r, returnPath(flow.Next), http.StatusFound)
}

// oidcFailed returns to the login page, which has a text for each reason.
func oidcFailed(w http.ResponseWriter, r *http.Request, reason string) {
	http.Redirect(w, r, "/login?sso="+reason, http.StatusFound)
}

func (c *oidcClient) readFlow(r *http.Request) (flow oidcFlow, ok bool) {
	cookie, err := r.Cookie(c.flowCookie("", 0).Name)
	if err != nil {
		return flow, false
	}
	data, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || json.Unmarshal(data, &flow) != nil {
		return flow, false
	}
	return flow, flow.State != "" && flow.Nonce != "" && flow.Verifier != ""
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
