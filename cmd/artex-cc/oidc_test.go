package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
