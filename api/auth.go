package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	authFile       = "auth.json"
	authLockFile   = "auth.lock"
	setupTokenFile = "setup-token.json"
	sessionCookie  = "artex-session"
	sessionTTL     = 7 * 24 * time.Hour
	// sessionMaxLifetime caps a session however often it is renewed.
	sessionMaxLifetime = 30 * 24 * time.Hour
	// sessionRenewEvery keeps renewal from rewriting auth.json on every request.
	sessionRenewEvery = time.Hour
	maxSessions       = 32
	minPasswordLen    = 8
)

type sessionHashKey struct{}

type AuthConfig struct {
	PasswordHash string `json:"password_hash"`
	// PasswordFile is where serve took the password from at its last start.
	PasswordFile string        `json:"password_file,omitempty"`
	Sessions     []authSession `json:"sessions,omitempty"`
	// OIDCSessions are apart, since 0.16.0 and earlier would take them for
	// password sessions and renew them. They drop this key instead.
	OIDCSessions []authSession `json:"oidc_sessions,omitempty"`
}

// authSession is a web UI login. Only the SHA-256 of the cookie's token is
// stored, so auth.json does not hold a usable cookie.
type authSession struct {
	Hash    string    `json:"hash"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
	// OIDC is set for OIDCSessions only.
	OIDC *oidcLogin `json:"oidc,omitempty"`
}

func WithAuthRequired(required bool) Option {
	return func(a *API) { a.authRequired = required }
}

// ErrLoginFile means that nothing can tell whether a web UI password is set.
var ErrLoginFile = errors.New("the web UI login file " + authFile + " cannot be used")

// readAuth returns the stored login, empty when no password was set yet. Only
// a missing file means that, and anything else is an ErrLoginFile, so that a
// damaged file never opens the first setup again.
func (a *API) readAuth() (AuthConfig, error) {
	var cfg AuthConfig
	if a.files == nil {
		return cfg, nil
	}
	err := a.files.ReadJSON(authFile, &cfg)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err == nil {
		if _, costErr := bcrypt.Cost([]byte(cfg.PasswordHash)); costErr != nil {
			err = errors.New("it holds no password hash")
		}
	}
	if err != nil {
		return cfg, fmt.Errorf("%w: %w", ErrLoginFile, err)
	}
	return cfg, nil
}

func (a *API) loadAuth() (AuthConfig, bool) {
	cfg, err := a.readAuth()
	return cfg, err == nil && cfg.PasswordHash != ""
}

// writeLoginFileError logs err too, but not for each of a flood of requests.
func (a *API) writeLoginFileError(w http.ResponseWriter, err error) {
	if a.loginFileLogs.take("login file") == 0 {
		slog.Error("web UI login refused", "err", err)
	}
	writeError(w, http.StatusServiceUnavailable, "the server cannot read its login file: set a new password with artex-cc web-password")
}

// lockAuth guards a read and rewrite of auth.json, against web-password in
// another process too: a session renewal would otherwise put back the password
// it had just replaced. web-password needs the same lock, so where the file
// system has none it refuses to run and the mutex is enough.
func (a *API) lockAuth() (unlock func()) {
	a.authMu.Lock()
	if a.files == nil {
		return a.authMu.Unlock
	}
	release, err := a.files.Lock(authLockFile)
	if err != nil {
		slog.Warn("locking the web UI login file failed", "err", err)
		return a.authMu.Unlock
	}
	return func() {
		release()
		a.authMu.Unlock()
	}
}

func hashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func sessionExpiry(created, now time.Time) time.Time {
	exp := now.Add(sessionTTL)
	if limit := created.Add(sessionMaxLifetime); exp.After(limit) {
		return limit
	}
	return exp
}

func (s authSession) live(now time.Time) bool {
	return now.Before(s.Expires) && now.Before(s.Created.Add(sessionMaxLifetime))
}

func pruneSessions(sessions []authSession, now time.Time) []authSession {
	return slices.DeleteFunc(sessions, func(s authSession) bool { return !s.live(now) })
}

// requestSession returns the live session the request's cookie names.
func (a *API) requestSession(r *http.Request, cfg AuthConfig, now time.Time) (authSession, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return authSession{}, false
	}
	return a.tokenSession(c.Value, cfg, now)
}

func (a *API) tokenSession(token string, cfg AuthConfig, now time.Time) (authSession, bool) {
	h := hashSessionToken(token)
	for _, s := range cfg.Sessions {
		if s.Hash == h && s.live(now) && s.OIDC == nil {
			return s, true
		}
	}
	for _, s := range cfg.OIDCSessions {
		if s.Hash == h && s.live(now) && s.OIDC != nil && a.oidc.admits(*s.OIDC) {
			return s, true
		}
	}
	return authSession{}, false
}

func newSession(now time.Time) (string, authSession, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", authSession{}, err
	}
	token := hex.EncodeToString(b)
	return token, authSession{Hash: hashSessionToken(token), Created: now, Expires: sessionExpiry(now, now)}, nil
}

func (a *API) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is off only for plain-HTTP access without allowed hosts or ARTEX_COOKIE_SECURE, so http://localhost login works
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		Secure:   a.secureCookie(r),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// startSession adds a new session to cfg, writes cfg and sets the session
// cookie. The caller holds lockAuth.
func (a *API) startSession(w http.ResponseWriter, r *http.Request, cfg AuthConfig) error {
	token, expires, err := a.addSession(cfg, nil)
	if err == nil {
		a.setSessionCookie(w, r, token, expires)
	}
	return err
}

// addSession adds a new session to cfg and writes cfg. login is nil for a
// login with the password. The caller holds lockAuth.
func (a *API) addSession(cfg AuthConfig, login *oidcLogin) (token string, expires time.Time, err error) {
	now := time.Now()
	token, s, err := newSession(now)
	if err != nil {
		return "", time.Time{}, err
	}
	cfg.Sessions, cfg.OIDCSessions = pruneSessions(cfg.Sessions, now), pruneSessions(cfg.OIDCSessions, now)
	list := &cfg.Sessions
	if login != nil {
		s.OIDC, s.Expires = login, now.Add(oidcSessionLifetime)
		list = &cfg.OIDCSessions
	}
	slices.SortFunc(*list, func(x, y authSession) int { return x.Created.Compare(y.Created) })
	if n := len(*list) - (maxSessions - 1); n > 0 {
		*list = (*list)[n:]
	}
	*list = append(*list, s)
	return token, s.Expires, a.files.WriteJSON(authFile, cfg)
}

func (a *API) renewSession(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return
	}
	h := hashSessionToken(c.Value)
	defer a.lockAuth()()
	cfg, ok := a.loadAuth()
	if !ok {
		return
	}
	now := time.Now()
	cfg.Sessions = pruneSessions(cfg.Sessions, now)
	i := slices.IndexFunc(cfg.Sessions, func(s authSession) bool { return s.Hash == h })
	if i < 0 {
		return
	}
	cfg.Sessions[i].Expires = sessionExpiry(cfg.Sessions[i].Created, now)
	if err := a.files.WriteJSON(authFile, cfg); err != nil {
		slog.Warn("renewing web UI session failed", "err", err)
		return
	}
	a.setSessionCookie(w, r, c.Value, cfg.Sessions[i].Expires)
}

func (a *API) endSession(hash string) error {
	defer a.lockAuth()()
	cfg, ok := a.loadAuth()
	if !ok {
		return nil
	}
	n := len(cfg.Sessions) + len(cfg.OIDCSessions)
	ended := func(s authSession) bool { return s.Hash == hash }
	cfg.Sessions, cfg.OIDCSessions = slices.DeleteFunc(cfg.Sessions, ended), slices.DeleteFunc(cfg.OIDCSessions, ended)
	if len(cfg.Sessions)+len(cfg.OIDCSessions) == n {
		return nil
	}
	return a.files.WriteJSON(authFile, cfg)
}

// secureCookie reports whether the session cookie should be Secure. Behind a
// reverse proxy ARTEX sees plain HTTP on loopback, so allowed hosts stand in
// for TLS there. X-Forwarded-Proto is not read, because ARTEX cannot tell a
// proxy's header from one a client sent directly.
func (a *API) secureCookie(r *http.Request) bool {
	if a.cookieSecure != nil {
		return *a.cookieSecure
	}
	return r.TLS != nil || len(a.allowedHosts) > 0
}

func (a *API) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.authRequired {
			next.ServeHTTP(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/auth/status", "/api/auth/init", "/api/auth/login":
			next.ServeHTTP(w, r)
			return
		}
		cfg, ok := a.loadAuth()
		now := time.Now()
		var s authSession
		if ok {
			s, ok = a.requestSession(r, cfg, now)
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if s.OIDC == nil && sessionExpiry(s.Created, now).Sub(s.Expires) >= sessionRenewEvery {
			a.renewSession(w, r)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionHashKey{}, s.Hash)))
	})
}

// sessionLive reports whether the session a request was authenticated with
// is still live, for streams that outlast the request's own check. Without
// auth there is no session to end.
func (a *API) sessionLive(r *http.Request) bool {
	hash, ok := r.Context().Value(sessionHashKey{}).(string)
	if !ok {
		return true
	}
	cfg, ok := a.loadAuth()
	if !ok {
		return false
	}
	now := time.Now()
	live := func(s authSession) bool { return s.Hash == hash && s.live(now) }
	return slices.ContainsFunc(cfg.Sessions, live) || slices.ContainsFunc(cfg.OIDCSessions, live)
}

func (a *API) registerAuthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/status", a.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/init", a.handleAuthInit)
	mux.HandleFunc("POST /api/auth/login", a.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/change-password", a.handleAuthChangePassword)
	mux.HandleFunc("POST /api/auth/logout", a.handleAuthLogout)
}

func (a *API) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	cfg, err := a.readAuth()
	writeJSON(w, http.StatusOK, map[string]bool{
		"initialized":   err != nil || cfg.PasswordHash != "",
		"auth_required": a.authRequired,
		"oidc":          a.oidc != nil,
	})
}

type passwordBody struct {
	Password string `json:"password"`
}

func (a *API) handleAuthInit(w http.ResponseWriter, r *http.Request) {
	if a.files == nil {
		writeError(w, http.StatusServiceUnavailable, "data directory not configured")
		return
	}
	if !a.authRequired {
		writeError(w, http.StatusConflict, "login is off on this server: start it with --auth to set a password")
		return
	}
	var body struct {
		Password   string `json:"password"`
		SetupToken string `json:"setup_token"`
	}
	if err := decodeAuthBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(body.Password) < minPasswordLen {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	defer a.lockAuth()()
	if cfg, err := a.readAuth(); err != nil {
		a.writeLoginFileError(w, err)
		return
	} else if cfg.PasswordHash != "" {
		writeError(w, http.StatusConflict, "already initialized")
		return
	}
	if a.setupToken == "" || subtle.ConstantTimeCompare([]byte(body.SetupToken), []byte(a.setupToken)) != 1 {
		writeError(w, http.StatusForbidden, "invalid setup token: the server prints it at startup while no password is set, and artex-cc web-info shows it again")
		return
	}
	if a.storeAuth(w, r, body.Password) {
		a.setupToken = ""
		if err := a.files.Delete(setupTokenFile); err != nil {
			slog.Warn("removing setup token file failed", "err", err)
		}
	}
}

type setupTokenState struct {
	Token string `json:"token"`
}

// IssueSetupToken returns the one-time token that POST /api/auth/init
// requires, or "" when auth is off or a password is already set. The token is
// kept owner-only in the data directory until a password is set, so a restart
// prints the same one and web-info can show it again. With auth on, a login
// file that cannot be read is an ErrLoginFile.
func (a *API) IssueSetupToken() (string, error) {
	if a.files == nil {
		return "", nil
	}
	defer a.lockAuth()()
	if _, err := a.readAuth(); err != nil && a.authRequired {
		return "", err
	}
	if cfg, ok := a.loadAuth(); ok || !a.authRequired {
		if ok && cfg.PasswordFile != "" {
			cfg.PasswordFile = ""
			if err := a.files.WriteJSON(authFile, cfg); err != nil {
				return "", err
			}
		}
		return "", a.files.Delete(setupTokenFile)
	}
	if tok := readSetupToken(a.files); tok != "" {
		a.setupToken = tok
		return tok, nil
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b)
	if err := a.files.WriteJSON(setupTokenFile, setupTokenState{Token: tok}); err != nil {
		return "", err
	}
	a.setupToken = tok
	return tok, nil
}

func readSetupToken(files *FileStore) string {
	var st setupTokenState
	if err := files.ReadJSON(setupTokenFile, &st); err != nil {
		return ""
	}
	if b, err := hex.DecodeString(st.Token); err != nil || len(b) != 16 {
		return ""
	}
	return st.Token
}

// LoginState reports, from the data directory alone, whether a web UI password
// is set and which setup token a running server accepts while none is.
func LoginState(dataDir string) (passwordSet bool, setupToken string) {
	a := &API{files: NewFileStore(dataDir)}
	if cfg, err := a.readAuth(); err != nil || cfg.PasswordHash != "" {
		return err == nil, ""
	}
	return false, readSetupToken(a.files)
}

// CheckLoginFile returns an ErrLoginFile when dataDir has a login file that
// cannot be read.
func CheckLoginFile(dataDir string) error {
	_, err := (&API{files: NewFileStore(dataDir)}).readAuth()
	return err
}

// storeAuth sets a new password with one session, the caller's, so every
// other session ends. The caller holds lockAuth.
func (a *API) storeAuth(w http.ResponseWriter, r *http.Request, password string) bool {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err == nil {
		err = a.startSession(w, r, AuthConfig{PasswordHash: string(hash)})
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	return true
}

func (a *API) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body passwordBody
	if err := decodeAuthBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	cfg, err := a.readAuth()
	if err != nil {
		a.writeLoginFileError(w, err)
		return
	}
	if cfg.PasswordHash == "" {
		writeError(w, http.StatusConflict, "not initialized")
		return
	}
	client := clientAttemptKey(r)
	if wait := a.authAttempts.take(client); wait > 0 {
		writeTooManyAttempts(w, wait)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(cfg.PasswordHash), []byte(body.Password)) != nil {
		writeError(w, http.StatusUnauthorized, "invalid password")
		return
	}
	defer a.lockAuth()()
	latest, ok := a.loadAuth()
	if !ok || latest.PasswordHash != cfg.PasswordHash {
		writeError(w, http.StatusUnauthorized, "invalid password")
		return
	}
	a.authAttempts.refund(client)
	if err := a.startSession(w, r, latest); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *API) handleAuthChangePassword(w http.ResponseWriter, r *http.Request) {
	if a.passwordFile {
		writeError(w, http.StatusConflict, "the password comes from the file ARTEX_WEB_PASSWORD_FILE names: change that file and restart the server")
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeAuthBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	defer a.lockAuth()()
	cfg, ok := a.loadAuth()
	if !ok {
		writeError(w, http.StatusConflict, "not initialized")
		return
	}
	s, live := a.requestSession(r, cfg, time.Now())
	if a.authRequired && !live {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	client := clientAttemptKey(r)
	var others []string
	if live {
		others = append(others, "session:"+s.Hash)
	}
	if wait := a.authAttempts.take(client, others...); wait > 0 {
		writeTooManyAttempts(w, wait)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(cfg.PasswordHash), []byte(body.CurrentPassword)) != nil {
		writeError(w, http.StatusUnauthorized, "invalid current password")
		return
	}
	a.authAttempts.refund(client, others...)
	if len(body.NewPassword) < minPasswordLen {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	a.storeAuth(w, r, body.NewPassword)
}

func (a *API) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		if err := a.endSession(hashSessionToken(c.Value)); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is off only for plain-HTTP access without allowed hosts or ARTEX_COOKIE_SECURE, so http://localhost login works
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   a.secureCookie(r),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
