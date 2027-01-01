package api

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// damagedLoginFiles leaves auth.json in dir in a state other than missing.
func damagedLoginFiles(t *testing.T) map[string]func(dir string) {
	t.Helper()
	content := func(s string) func(string) {
		return func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, authFile), []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	files := map[string]func(string){
		"empty":          content(""),
		"cut off":        content(`{"password_hash": "$2a$10$abcdefgh`),
		"not JSON":       content("\x00\x00\x00\x00"),
		"null":           content("null"),
		"no hash":        content(`{"sessions":[]}`),
		"not a hash":     content(`{"password_hash":"s3cret"}`),
		"truncated hash": content(`{"password_hash":"$2a$10$abcdefgh"}`),
	}
	if runtime.GOOS != "windows" {
		files["link out of the directory"] = func(dir string) {
			if err := os.Symlink("/etc/passwd", filepath.Join(dir, authFile)); err != nil {
				t.Fatal(err)
			}
		}
		if os.Geteuid() != 0 {
			files["unreadable"] = func(dir string) {
				content(`{}`)(dir)
				if err := os.Chmod(filepath.Join(dir, authFile), 0); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return files
}

func newLoginDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".artex.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDamagedLoginFileIssuesNoSetupToken(t *testing.T) {
	for name, damage := range damagedLoginFiles(t) {
		t.Run(name, func(t *testing.T) {
			dir := newLoginDir(t)
			pending, err := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true)).IssueSetupToken()
			if err != nil || pending == "" {
				t.Fatal(pending, err)
			}
			damage(dir)
			a := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true))
			if tok, err := a.IssueSetupToken(); tok != "" || !errors.Is(err, ErrLoginFile) || !strings.Contains(err.Error(), "auth.json") || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("token %q, %v", tok, err)
			}
			if set, tok := LoginState(dir); set || tok != "" {
				t.Errorf("LoginState = %v %q", set, tok)
			}
			if err := CheckLoginFile(dir); !errors.Is(err, ErrLoginFile) {
				t.Errorf("CheckLoginFile = %v", err)
			}

			if _, err := SetWebPassword(dir, parsePassword(t, "battery staple")); err != nil {
				t.Fatalf("web-password: %v", err)
			}
			if tok, err := a.IssueSetupToken(); tok != "" || err != nil {
				t.Errorf("after web-password: token %q, %v", tok, err)
			}
			loginCookie(t, a.Handler(), "battery staple")
		})
	}
}

func TestLoginFileDamagedWhileRunning(t *testing.T) {
	for name, damage := range damagedLoginFiles(t) {
		for _, setUp := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				dir := newLoginDir(t)
				a := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true))
				h := a.Handler()
				init := initBody(t, a, "correct horse")
				var cookies []*http.Cookie
				if setUp {
					w := authDo(h, "POST", "/api/auth/init", init)
					cookies = append(cookies, sessionFrom(t, w))
					if err := os.Remove(filepath.Join(dir, authFile)); err != nil {
						t.Fatal(err)
					}
				}
				damage(dir)
				if w := authDo(h, "GET", "/api/auth/status", ""); !strings.Contains(w.Body.String(), `"initialized":true`) {
					t.Errorf("status offers setup: %s", w.Body)
				}
				for path, body := range map[string]string{"/api/auth/init": init, "/api/auth/login": `{"password":"correct horse"}`} {
					if w := authDo(h, "POST", path, body); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "web-password") {
						t.Errorf("%s: %d %s", path, w.Code, w.Body)
					}
				}
				if w := authDo(h, "GET", authedPath, "", cookies...); w.Code != http.StatusUnauthorized {
					t.Errorf("%s: %d", authedPath, w.Code)
				}
				if _, err := SetWebPassword(dir, parsePassword(t, "battery staple")); err != nil {
					t.Fatal(err)
				}
				loginCookie(t, h, "battery staple")
			})
		}
	}
}

func TestPasswordFileReplacesADamagedLoginFile(t *testing.T) {
	for name, damage := range damagedLoginFiles(t) {
		t.Run(name, func(t *testing.T) {
			dir := newLoginDir(t)
			damage(dir)
			a := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true))
			if replaced, err := a.UsePasswordFile(parsePassword(t, "battery staple"), "/pw"); replaced || err != nil {
				t.Fatal(replaced, err)
			}
			loginCookie(t, a.Handler(), "battery staple")
		})
	}
}

func TestDamagedLoginFileWithLoginOff(t *testing.T) {
	dir := newLoginDir(t)
	damagedLoginFiles(t)["empty"](dir)
	a := New(nil, nil, 1, 1, WithDataDir(dir))
	if tok, err := a.IssueSetupToken(); tok != "" || err != nil {
		t.Errorf("token %q, %v", tok, err)
	}
	if w := authDo(a.Handler(), "GET", authedPath, ""); w.Code != http.StatusOK {
		t.Errorf("without login: %d", w.Code)
	}
}

func TestSetWebPasswordReplacesAnUnusableLockFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a user whom permissions stop")
	}
	dir := newLoginDir(t)
	if err := os.WriteFile(filepath.Join(dir, authLockFile), nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := SetWebPassword(dir, parsePassword(t, "battery staple")); err != nil {
		t.Error(err)
	}
}

func TestDamagedLoginFileIsLogged(t *testing.T) {
	dir := t.TempDir()
	damagedLoginFiles(t)["empty"](dir)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	h := New(nil, nil, 1, 1, WithDataDir(dir), WithAuthRequired(true)).Handler()
	for range 50 {
		if w := authDo(h, "POST", "/api/auth/login", `{"password":"s3cret horse"}`); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("login: %d", w.Code)
		}
	}
	if n := strings.Count(logs.String(), "web UI login refused"); n != authAttemptsPerKey || !strings.Contains(logs.String(), authFile) || strings.Contains(logs.String(), "s3cret") {
		t.Errorf("%d log lines: %.500s", n, &logs)
	}
}
