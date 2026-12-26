// Package oob is ARTEX's client of an interactsh server, the out-of-band
// interaction endpoint for blind vulnerability classes. It never listens
// itself: it registers a correlation id with the server, hands out subdomains
// under it, and polls the server for the callbacks they receive. The server,
// not ARTEX, answers DNS, HTTP and the other protocols on the public internet.
package oob

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// interactsh matches a callback by a 33-character label: the client's
// 20-character correlation id followed by a 13-character nonce.
const (
	correlationIDLength = 20
	nonceLength         = 13
	SubdomainLength     = correlationIDLength + nonceLength
)

const (
	// zbase32's alphabet. interactsh (since v1.4.0) drops any correlation
	// label containing 0, 2, l or v, so a plain base36 nonce would rarely
	// match; zbase32 excludes exactly those characters.
	nonceAlphabet = "ybndrfg8ejkmcpqxot1uwisza345h769"

	maxErrorBody     = 512
	defaultHTTPLimit = 30 * time.Second

	// maxPollItems caps how many callbacks are kept from one poll.
	maxPollItems = 50000
)

// maxPollResponse bounds one poll reply overall, a memory backstop above the
// per-item limits; maxPollItem is the largest base64 callback kept, a bigger
// one skipped so a single huge body does not stand for the rest. Both are
// variables so tests can lower them.
var (
	maxPollResponse int64 = 128 << 20
	maxPollItem           = 4 << 20
)

// ErrNotRegistered is what Poll returns when the server refuses the
// client's correlation id or secret, as after the server restarts and forgets
// its registrations.
var ErrNotRegistered = errors.New("the interactsh server does not know this client's correlation id")

// ErrTokenRefused is what the client returns when the server rejects the
// token (ARTEX_OOB_TOKEN). It is a configuration error, so it is fatal at
// startup, unlike an unreachable server.
var ErrTokenRefused = errors.New("interactsh server refused the token (ARTEX_OOB_TOKEN)")

// Config says which interactsh server to use. Domain is the domain callbacks
// are sent to, when it differs from ServerURL's host, as when serve reaches
// the server by an internal name. SessionPath keeps the client's registration
// between runs, so a callback that arrives while serve is stopped is polled by
// the next one; empty keeps it in memory.
type Config struct {
	ServerURL   string
	Domain      string
	Token       string
	SessionPath string
	HTTPClient  *http.Client
}

// session is the registration the server knows the client by.
type session struct {
	ServerURL     string `json:"server_url"`
	CorrelationID string `json:"correlation_id"`
	SecretKey     string `json:"secret_key"`
	PrivateKey    string `json:"private_key"`
}

// Client is registered with one interactsh server. It is safe for concurrent
// use.
type Client struct {
	server        *url.URL
	domain        string
	token         string
	http          *http.Client
	key           *rsa.PrivateKey
	correlationID string
	secret        string
	persistent    bool
}

// New registers a client with the server in cfg, resuming the session in
// cfg.SessionPath when it was made for the same server.
func New(ctx context.Context, cfg Config) (*Client, error) {
	server, err := url.Parse(strings.TrimSpace(cfg.ServerURL))
	if err != nil {
		// url.Error quotes the URL, which may carry a password.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return nil, fmt.Errorf("interactsh server URL: %w", err)
	}
	if (server.Scheme != "http" && server.Scheme != "https") || server.Host == "" {
		return nil, fmt.Errorf("interactsh server URL %q: want http:// or https:// and a host", server.Redacted())
	}
	server.Path = strings.TrimRight(server.Path, "/")
	server.RawQuery, server.Fragment = "", ""
	domain := strings.Trim(strings.ToLower(strings.TrimSpace(cfg.Domain)), ".")
	if domain == "" {
		domain = strings.ToLower(server.Hostname())
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		// A redirect would resend the secret key, and the registration, to
		// wherever the response pointed.
		httpClient = &http.Client{
			Timeout:       defaultHTTPLimit,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	c := &Client{server: server, domain: domain, token: cfg.Token, http: httpClient, persistent: cfg.SessionPath != ""}

	sess, _, err := loadOrCreateSession(cfg.SessionPath, server.String())
	if err != nil {
		return nil, err
	}
	if err := c.useSession(sess); err != nil {
		if cfg.SessionPath != "" {
			return nil, fmt.Errorf("%w; delete %s to start a new session", err, cfg.SessionPath)
		}
		return nil, err
	}
	if err := c.register(ctx); err != nil {
		// A refused token is a configuration error, so fail fast. Otherwise
		// registration must not hold up serve: the server may be unreachable,
		// or may still hold a resumed registration and refuse to take it
		// again. Either way the first poll shows whether the server knows this
		// client and reregisters if not. The error is redacted (no token, no
		// secret) by do and statusError.
		if errors.Is(err, ErrTokenRefused) {
			return nil, err
		}
		slog.Warn("could not register with the interactsh server at startup; will try again on the first fetch", "server", server.Redacted(), "err", err)
	}
	return c, nil
}

// statusError is a reply other than 200 from the server.
type statusError struct {
	op     string
	status int
	text   string
	body   string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("interactsh %s: %s: %s", e.op, e.text, e.body)
}

// Domain is the domain callbacks are sent to.
func (c *Client) Domain() string { return c.domain }

// ServerHost is the interactsh server's host, without any port, for checking
// it against the known public servers.
func (c *Client) ServerHost() string { return c.server.Hostname() }

// NewSubdomain returns a fresh 33-character correlation label. A name under
// it, such as label.Domain(), reaches the server and is polled by this
// client.
func (c *Client) NewSubdomain() (string, error) {
	nonce, err := randomString(nonceAlphabet, nonceLength)
	if err != nil {
		return "", err
	}
	return c.correlationID + nonce, nil
}

// Poll fetches and decrypts the callbacks the server has queued for this
// client, which the server then drops. A callback that cannot be decrypted is
// logged and skipped.
func (c *Client) Poll(ctx context.Context) ([]tools.OOBInteraction, error) {
	q := url.Values{"id": {c.correlationID}, "secret": {c.secret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("poll")+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusBadRequest {
		return nil, fmt.Errorf("%w: %s", ErrNotRegistered, c.errorBody(resp.Body))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{op: "poll", status: resp.StatusCode, text: resp.Status, body: c.errorBody(resp.Body)}
	}
	data, aesKey, skipped, err := decodePoll(io.LimitReader(resp.Body, maxPollResponse))
	if err != nil {
		return nil, fmt.Errorf("interactsh poll response: %w", err)
	}
	if skipped > 0 {
		slog.Warn("skipped interactsh callbacks too large to read in a poll; the rest were kept", "skipped", skipped)
	}
	if len(data) == 0 {
		return nil, nil
	}
	key, err := c.decryptKey(aesKey)
	if err != nil {
		return nil, err
	}
	out := make([]tools.OOBInteraction, 0, len(data))
	for _, item := range data {
		plain, err := decryptItem(key, item)
		if err != nil {
			slog.Warn("skipping an interactsh callback that could not be decrypted", "err", err)
			continue
		}
		var w wireInteraction
		if err := json.Unmarshal(plain, &w); err != nil {
			slog.Warn("skipping an interactsh callback that is not valid JSON", "err", err)
			continue
		}
		out = append(out, toInteraction(w, c.domain))
	}
	return out, nil
}

// decodePoll reads an interactsh poll reply as a stream, so one oversized
// callback is skipped rather than losing the whole batch. It collects the
// base64 items in data (skipping any over maxPollItem or past maxPollItems,
// counted in skipped) and the aes_key, which interactsh sends after the data.
func decodePoll(r io.Reader) (data []string, aesKey string, skipped int, err error) {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil {
		return nil, "", 0, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, "", 0, errors.New("want a JSON object")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, "", 0, err
		}
		switch field, _ := keyTok.(string); field {
		case "data":
			if data, skipped, err = decodeItems(dec); err != nil {
				return nil, "", 0, err
			}
		case "aes_key":
			if err := dec.Decode(&aesKey); err != nil {
				return nil, "", 0, err
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return nil, "", 0, err
			}
		}
	}
	return data, aesKey, skipped, nil
}

// decodeItems reads the data array element by element, keeping each base64
// string under maxPollItem and at most maxPollItems of them, counting the rest
// in skipped.
func decodeItems(dec *json.Decoder) (items []string, skipped int, err error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, 0, err
	}
	if tok == nil { // "data": null, as an empty poll sends
		return nil, 0, nil
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return nil, 0, errors.New("data is not an array")
	}
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, skipped, err
		}
		if len(raw) > maxPollItem || len(items) >= maxPollItems {
			skipped++
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			skipped++
			continue
		}
		items = append(items, s)
	}
	if _, err := dec.Token(); err != nil { // closing ]
		return nil, skipped, err
	}
	return items, skipped, nil
}

// Reregister registers the client's session again, after Poll returned
// ErrNotRegistered.
func (c *Client) Reregister(ctx context.Context) error { return c.register(ctx) }

// Close deregisters an in-memory session. A session kept in SessionPath stays
// registered, so callbacks keep queueing on the server until the next run
// polls them.
func (c *Client) Close(ctx context.Context) error {
	if c.persistent {
		return nil
	}
	return c.post(ctx, "deregister", map[string]string{"correlation-id": c.correlationID, "secret-key": c.secret})
}

func (c *Client) register(ctx context.Context) error {
	der, err := x509.MarshalPKIXPublicKey(&c.key.PublicKey)
	if err != nil {
		return err
	}
	pub := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: der})
	return c.post(ctx, "register", map[string]string{
		"public-key":     base64.StdEncoding.EncodeToString(pub),
		"secret-key":     c.secret,
		"correlation-id": c.correlationID,
	})
}

func (c *Client) post(ctx context.Context, path string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(path), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &statusError{op: path, status: resp.StatusCode, text: resp.Status, body: c.errorBody(resp.Body)}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
	return nil
}

func (c *Client) do(req *http.Request) (*http.Response, error) {
	if c.token != "" {
		req.Header.Set("Authorization", c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			// The poll URL carries the secret key.
			return nil, fmt.Errorf("interactsh %s %s: %w", req.Method, c.server.Redacted(), uerr.Err)
		}
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		defer resp.Body.Close()
		return nil, fmt.Errorf("%w: %s", ErrTokenRefused, resp.Status)
	}
	return resp, nil
}

func (c *Client) endpoint(path string) string {
	u := *c.server
	u.Path += "/" + path
	return u.String()
}

func (c *Client) useSession(s session) error {
	block, _ := pem.Decode([]byte(s.PrivateKey))
	if block == nil {
		return errors.New("interactsh session: private key is not PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return fmt.Errorf("interactsh session: %w", err)
	}
	if !validCorrelationID(s.CorrelationID) {
		return fmt.Errorf("interactsh session: correlation id %q is not an xid", s.CorrelationID)
	}
	if s.SecretKey == "" {
		return errors.New("interactsh session: secret key is empty")
	}
	c.key, c.correlationID, c.secret = key, s.CorrelationID, s.SecretKey
	return nil
}

func (c *Client) decryptKey(encoded string) ([]byte, error) {
	sealed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("interactsh poll: aes_key: %w", err)
	}
	key, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, c.key, sealed, nil)
	if err != nil {
		return nil, fmt.Errorf("interactsh poll: aes_key: %w", err)
	}
	if _, err := aes.NewCipher(key); err != nil {
		return nil, fmt.Errorf("interactsh poll: aes_key: %w", err)
	}
	return key, nil
}

// decryptItem opens one callback: AES in CTR mode, the IV first. CTR is
// interactsh's wire format since v1.3.0 (it used CFB before), not a choice
// made here; the key is fresh per poll and sealed to this client's RSA key.
func decryptItem(key []byte, encoded string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	if len(raw) < aes.BlockSize {
		return nil, errors.New("ciphertext shorter than one block")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	iv, data := raw[:aes.BlockSize], raw[aes.BlockSize:]
	cipher.NewCTR(block, iv).XORKeyStream(data, data)
	return data, nil
}

// errSessionUnreadable is a session file that is not valid JSON.
var errSessionUnreadable = errors.New("interactsh session file is unreadable")

// loadOrCreateSession reads the session at path when it was made for server,
// and otherwise makes a new one and, when path is set, writes it there
// owner-only. resumed reports whether it was read.
func loadOrCreateSession(path, server string) (s session, resumed bool, err error) {
	replace := false
	if path != "" {
		raw, err := os.ReadFile(path)
		switch {
		case err == nil:
			if err := json.Unmarshal(raw, &s); err != nil {
				return s, false, fmt.Errorf("%w %s: %w; delete it to start a new session", errSessionUnreadable, path, err)
			}
			if s.ServerURL == server {
				return s, true, nil
			}
			replace = true
		case !errors.Is(err, os.ErrNotExist):
			return s, false, fmt.Errorf("interactsh session: %w", err)
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return s, false, err
	}
	id, err := newCorrelationID()
	if err != nil {
		return s, false, err
	}
	s = session{
		ServerURL:     server,
		CorrelationID: id,
		SecretKey:     uuid.NewString(),
		PrivateKey:    string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
	}
	if path == "" {
		return s, false, nil
	}
	if err := writeSession(path, s, replace); err != nil {
		if !replace && errors.Is(err, os.ErrExist) {
			// Another serve on this data directory wrote one first: share it,
			// so the tokens both hand out are polled by whichever runs. On a
			// filesystem without hard links it writes the file in place, so
			// give it a moment to finish before reading it as broken.
			for range 20 {
				s, resumed, err = loadOrCreateSession(path, server)
				if !errors.Is(err, errSessionUnreadable) {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			return s, resumed, err
		}
		return s, false, err
	}
	return s, false, nil
}

// writeSession writes s to path owner-only. Unless replace is set it never
// overwrites a file already there, and returns an error wrapping os.ErrExist.
func writeSession(path string, s session, replace bool) error {
	raw, err := json.MarshalIndent(s, "", "  ") //nolint:gosec // the session file is the key's owner-only home
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("interactsh session: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".oob-session-*")
	if err != nil {
		return fmt.Errorf("interactsh session: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("interactsh session: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("interactsh session: %w", err)
	}
	if replace {
		err = os.Rename(tmp.Name(), path)
	} else if err = os.Link(tmp.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		// A filesystem without hard links: create the file exclusively
		// instead. A concurrent reader may see it part-written, and
		// loadOrCreateSession waits for that.
		err = writeExclusive(path, raw)
	}
	if err != nil {
		return fmt.Errorf("interactsh session: %w", err)
	}
	return nil
}

func writeExclusive(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// correlationIDEncoding is how interactsh spells an xid: base32hex,
// lowercase, unpadded.
var correlationIDEncoding = base32.NewEncoding("0123456789abcdefghijklmnopqrstuv").WithPadding(base32.NoPadding)

// newCorrelationID returns 12 random bytes spelled as an xid, whose last
// character's spare bits are zero, which interactsh checks. A random string
// of the same alphabet would fail that check most of the time.
func newCorrelationID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return correlationIDEncoding.EncodeToString(b), nil
}

func validCorrelationID(s string) bool {
	if len(s) != correlationIDLength {
		return false
	}
	b, err := correlationIDEncoding.DecodeString(s)
	return err == nil && len(b) == 12 && correlationIDEncoding.EncodeToString(b) == s
}

func randomString(alphabet string, n int) (string, error) {
	max := big.NewInt(int64(len(alphabet)))
	b := make([]byte, n)
	for i := range b {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = alphabet[v.Int64()]
	}
	return string(b), nil
}

// errorBody is the start of a reply the server refused with, without the
// secret key or the auth token, which a proxy in front of the server may echo
// back (the token travels in the Authorization header). It reads past the cut
// so an echo the cut would split is still found.
func (c *Client) errorBody(r io.Reader) string {
	extra := len(c.secret)
	if len(c.token) > extra {
		extra = len(c.token)
	}
	raw, _ := io.ReadAll(io.LimitReader(r, int64(maxErrorBody+extra)))
	text := strings.ReplaceAll(string(raw), c.secret, "[secret]")
	if c.token != "" {
		text = strings.ReplaceAll(text, c.token, "[token]")
	}
	return strings.TrimSpace(strings.ToValidUTF8(text[:min(len(text), maxErrorBody)], "?"))
}
