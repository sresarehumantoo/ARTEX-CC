package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServeRefusesBadOIDCSettings(t *testing.T) {
	if args := os.Getenv("ARTEX_TEST_SERVE_ARGS"); args != "" {
		cmdServe(strings.Fields(args))
		os.Exit(0)
	}
	secret := filepath.Join(passwordFileDir(t), "secret")
	if err := os.WriteFile(secret, []byte("s3cret-of-the-client"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := []string{"ARTEX_OIDC_ISSUER=https://auth.example.com", "ARTEX_OIDC_CLIENT_ID=artex-cc", "ARTEX_OIDC_CLIENT_SECRET_FILE=" + secret,
		"ARTEX_OIDC_ALLOW=sub:x", "ARTEX_PUBLIC_URL=https://artex.example.com", "ARTEX_ALLOWED_HOSTS=artex.example.com"}
	for env, want := range map[string]string{
		"ARTEX_OIDC_ALLOW=":                             "ARTEX_OIDC_ALLOW is empty",
		"ARTEX_OIDC_ALLOW=admins":                       "ARTEX_OIDC_ALLOW: entry 1",
		"ARTEX_OIDC_ISSUER=":                            "ARTEX_OIDC_ISSUER is empty",
		"ARTEX_OIDC_ISSUER=http://auth.example.com":     "ARTEX_OIDC_ISSUER must be an https URL",
		"ARTEX_OIDC_ISSUER=http://localhost:9091":       "ARTEX_OIDC_ISSUER must be an https URL",
		"ARTEX_OIDC_CLIENT_SECRET_FILE=/missing/s3cret": "ARTEX_OIDC_CLIENT_SECRET_FILE: ",
		"ARTEX_ALLOWED_HOSTS=":                          "ARTEX_ALLOWED_HOSTS",
	} {
		data := filepath.Join(t.TempDir(), "data")
		cmd := exec.Command(os.Args[0], "-test.run=^TestServeRefusesBadOIDCSettings$")
		cmd.Env = append(append(os.Environ(), good...), env, "ARTEX_TEST_SERVE_ARGS=--web --pg postgres://127.0.0.1:1/none --data "+data)
		out, err := cmd.CombinedOutput()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || !strings.Contains(string(out), "error: ") || !strings.Contains(string(out), want) {
			t.Errorf("%s: %v, want status 1 and %q: %s", env, err, want, out)
		}
		if strings.Contains(string(out), "s3cret-of") {
			t.Errorf("%s: the output holds the secret: %s", env, out)
		}
		if _, err := os.Stat(data); !os.IsNotExist(err) {
			t.Errorf("%s: serve touched the data directory: %v", env, err)
		}
	}
}

// signInProvider answers every token request with a login of the user "owner"
// and the nonce it was last given.
func signInProvider(t *testing.T, nonce *string) *httptest.Server {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := map[string]any{
			"issuer": srv.URL, "authorization_endpoint": srv.URL + "/authorize", "token_endpoint": srv.URL + "/token", "jwks_uri": srv.URL + "/keys",
			"keys": []map[string]string{{"kty": "RSA", "kid": "k", "alg": "RS256", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}},
		}
		if r.URL.Path == "/token" {
			claims, _ := json.Marshal(map[string]any{"iss": srv.URL, "sub": "owner", "aud": "artex-cc", "nonce": *nonce, "exp": time.Now().Add(time.Hour).Unix()})
			in := b64([]byte(`{"alg":"RS256","kid":"k"}`)) + "." + b64(claims)
			sum := sha256.Sum256([]byte(in))
			sig, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, sum[:])
			if err != nil {
				t.Error(err)
			}
			answer = map[string]any{"access_token": "x", "token_type": "Bearer", "id_token": in + "." + b64(sig)}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestServeSignsInWithOIDC(t *testing.T) {
	if args := os.Getenv("ARTEX_TEST_SERVE_ARGS"); args != "" {
		if strings.HasPrefix(args, "init ") {
			cmdInit(strings.Fields(args)[1:])
		} else {
			cmdServe(strings.Fields(args))
		}
		os.Exit(0)
	}
	dsn := os.Getenv("ARTEX_TEST_PG")
	if dsn == "" {
		t.Skip("ARTEX_TEST_PG not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	var nonce string
	provider := signInProvider(t, &nonce)
	dir := passwordFileDir(t)
	data := filepath.Join(dir, "data")
	file := func(name string, content []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	env := append(os.Environ(), "ARTEX_PG="+dsn, "ARTEX_AUTH=", "ARTEX_CHAT_SHELL=off", "ARTEX_EXEC_EGRESS=off",
		"SSL_CERT_FILE="+file("ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw})),
		"ARTEX_WEB_PASSWORD_FILE="+file("pw", []byte("correct horse")), "ARTEX_OIDC_CLIENT_SECRET_FILE="+file("secret", []byte("s3cret")),
		"ARTEX_OIDC_ISSUER="+provider.URL, "ARTEX_OIDC_CLIENT_ID=artex-cc", "ARTEX_PUBLIC_URL=https://artex.example.com", "ARTEX_ALLOWED_HOSTS=artex.example.com")
	command := func(args string, more ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestServeSignsInWithOIDC$")
		cmd.Env = append(append(env, "ARTEX_TEST_SERVE_ARGS="+args+" --data "+data), more...)
		return cmd
	}
	if out, err := command("init --goal single-sign-on").CombinedOutput(); err != nil {
		t.Fatalf("init: %v: %s", err, out)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	get := func(path string, cookies ...*http.Cookie) *http.Response {
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+addr+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "artex.example.com"
		for _, c := range cookies {
			req.AddCookie(c)
		}
		res, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req)
		if err != nil {
			return nil
		}
		res.Body.Close()
		return res
	}
	serve := func(allow string) (stop func()) {
		t.Helper()
		cmd := command("--web --no-plugins --listen "+addr, "ARTEX_OIDC_ALLOW="+allow)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stop = func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if t.Failed() {
				t.Logf("serve: %s", &stderr)
			}
		}
		for get("/api/auth/status") == nil {
			if ctx.Err() != nil {
				stop()
				t.Fatalf("serve did not start: %s", &stderr)
			}
			time.Sleep(50 * time.Millisecond)
		}
		return stop
	}

	stop := serve("sub:owner")
	if res := get("/api/conversations"); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("without a login: %d", res.StatusCode)
	}
	start := get("/oidc/login")
	to, err := url.Parse(start.Header.Get("Location"))
	if err != nil || !strings.HasPrefix(to.String(), provider.URL+"/authorize?") {
		stop()
		t.Fatalf("/oidc/login: %d to %q", start.StatusCode, to)
	}
	nonce = to.Query().Get("nonce")
	done := get("/oidc/callback?code=x&state="+to.Query().Get("state"), start.Cookies()...)
	if done.Header.Get("Location") != "/" {
		t.Errorf("callback: %d to %q", done.StatusCode, done.Header.Get("Location"))
	}
	if res := get("/api/conversations", done.Cookies()...); res.StatusCode != http.StatusOK {
		t.Errorf("after the sign-in: %d", res.StatusCode)
	}
	stop()

	serve("sub:someone-else")()
	auth, err := os.ReadFile(filepath.Join(data, "auth.json"))
	if err != nil || !bytes.Contains(auth, []byte("password_hash")) || bytes.Contains(auth, []byte("owner")) {
		t.Errorf("auth.json after the user left the allow list: %s, %v", auth, err)
	}
}
