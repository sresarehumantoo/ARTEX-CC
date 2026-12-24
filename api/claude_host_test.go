package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func clearHostCredentialVars(t *testing.T) {
	t.Helper()
	for _, name := range hostCredentialVars {
		t.Setenv(name, "")
	}
}

const signedOutOutput = `echo '{"loggedIn":false,"authMethod":"none","apiProvider":"firstParty"}'
exit 1
`

func TestCheckHostClaude(t *testing.T) {
	for _, tc := range []struct {
		name, script, env string
		state, reason     string
		method, provider  string
	}{
		{name: "login", script: `echo '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty"}'`, state: HostClaudeSignedIn, method: "claude.ai", provider: "firstParty"},
		{name: "api key", env: "ANTHROPIC_API_KEY", script: `echo '{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty"}'`, state: HostClaudeSignedIn, method: "api_key", provider: "firstParty"},
		{name: "bedrock", env: "CLAUDE_CODE_USE_BEDROCK", script: `echo '{"loggedIn":true,"authMethod":"third_party","apiProvider":"bedrock"}'`, state: HostClaudeSignedIn, method: "third_party", provider: "bedrock"},
		{name: "signed out", script: signedOutOutput, state: HostClaudeSignedOut},
		{name: "gateway without a credential claude counts", env: "ANTHROPIC_BASE_URL", script: signedOutOutput, state: HostClaudeUnknown, reason: hostClaudeEnv},
		{name: "not json", script: "echo oops; echo sk-ant-secret >&2; exit 1", state: HostClaudeUnknown, reason: hostClaudeCheckFailed},
		{name: "json without a verdict", script: "echo '{}'", state: HostClaudeUnknown, reason: hostClaudeCheckFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearHostCredentialVars(t)
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			st := checkHostClaude(context.Background(), writeFakeClaude(t, tc.script+"\n"), "")
			if st.State != tc.state || st.Reason != tc.reason || st.AuthMethod != tc.method || st.APIProvider != tc.provider || st.CheckedAt == "" {
				t.Errorf("status = %+v", st)
			}
		})
	}
	st := checkHostClaude(context.Background(), filepath.Join(t.TempDir(), "claude"), "")
	if st.State != HostClaudeUnknown || st.Reason != hostClaudeNoBinary {
		t.Errorf("missing binary = %+v", st)
	}
}

func TestCheckHostClaudeStopsAtTheDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	st := checkHostClaude(ctx, writeFakeClaude(t, "sleep 30\necho '{\"loggedIn\":false}'\n"), "")
	if st.State != HostClaudeUnknown || st.Reason != hostClaudeCheckFailed {
		t.Errorf("status = %+v", st)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
}

func hostStatus(t *testing.T, method, url string) HostClaudeStatus {
	t.Helper()
	resp, body := doJSON(t, method, url, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s = %d: %s", method, url, resp.StatusCode, body)
	}
	if strings.Contains(string(body), "secret") {
		t.Errorf("response holds claude's output: %s", body)
	}
	var st HostClaudeStatus
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestHostClaudeRoutes(t *testing.T) {
	clearHostCredentialVars(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "/srv/claude")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8788")
	dir := t.TempDir()
	calls, login := filepath.Join(dir, "calls"), filepath.Join(dir, "login")
	bin := writeFakeClaude(t, `echo "$*|$CLAUDE_CONFIG_DIR|$HTTPS_PROXY" >> '`+calls+`'
echo secret >&2
if [ -e '`+login+`' ]; then echo '{"loggedIn":true,"authMethod":"claude.ai","email":"op@example.com","token":"secret"}'; exit 0; fi
`+signedOutOutput)
	r := NewRunner(bin, "", t.TempDir(), 1)
	r.SetUserConfig(true)
	a := New(&mockStore{}, nil, 1, 1, WithDataDir(t.TempDir()), WithRunner(r), WithClaudeBin("/nonexistent"))
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	url := srv.URL + "/api/claude/accounts/host"

	if st := hostStatus(t, "GET", url); st.State != HostClaudeSignedOut {
		t.Errorf("first check = %+v", st)
	}
	if err := os.WriteFile(login, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if st := hostStatus(t, "GET", url); st.State != HostClaudeSignedOut {
		t.Errorf("a repeated read ran claude again: %+v", st)
	}
	if st := hostStatus(t, "POST", url+"/refresh"); st.State != HostClaudeSignedIn || st.Email != "op@example.com" {
		t.Errorf("forced check = %+v", st)
	}
	if st := hostStatus(t, "GET", url); st.State != HostClaudeSignedIn {
		t.Errorf("read after the forced check = %+v", st)
	}
	got, _ := os.ReadFile(calls)
	line := "--setting-sources user auth status --json|/srv/claude|\n"
	if string(got) != line+line {
		t.Errorf("claude ran as:\n%s", got)
	}
}

func TestHostClaudeCacheSharesChecks(t *testing.T) {
	var h hostClaudeCache
	var runs atomic.Int32
	release := make(chan struct{})
	check := func(context.Context) HostClaudeStatus {
		n := runs.Add(1)
		<-release
		return HostClaudeStatus{Email: strings.Repeat("x", int(n))}
	}

	first, cancel := context.WithCancel(context.Background())
	gone := make(chan error)
	go func() {
		_, err := h.get(first, false, check)
		gone <- err
	}()
	waitFor(t, func() bool { return runs.Load() == 1 })
	cancel()
	if err := <-gone; err == nil {
		t.Error("a canceled request got a status")
	}

	var wg sync.WaitGroup
	results := make([]HostClaudeStatus, 9)
	for i := range results {
		wg.Go(func() { results[i], _ = h.get(context.Background(), i == 0, check) })
	}
	time.Sleep(50 * time.Millisecond)
	if n := runs.Load(); n != 1 {
		t.Errorf("%d checks at once", n)
	}
	close(release)
	wg.Wait()
	if results[0].Email != "xx" {
		t.Errorf("the forced check returned one started before it: %q", results[0].Email)
	}
	if n := runs.Load(); n != 2 {
		t.Errorf("%d checks, want the shared one and the forced one", n)
	}
}

func TestObserveAuthFailure(t *testing.T) {
	for _, tc := range []struct {
		name, result string
		want         bool
	}{
		{"no credential", `"api_error_status":null,"api_error":"no_credential"`, true},
		{"rejected key", `"api_error_status":401,"api_error_type":"authentication_error"`, true},
		{"revoked token", `"api_error_status":403,"api_error_type":"permission_error","api_error":"token_revoked"`, true},
		{"other 403", `"api_error_status":403,"api_error_type":"permission_error"`, false},
		{"usage limit", `"api_error_status":429,"api_error_type":"rate_limit_error","api_error":"usage_limit_reached"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestChatStore(t)
			r := NewRunner("claude", "", t.TempDir(), 1)
			r.Bind(store, NewHub())
			conv, _ := store.Create(CreateConversationRequest{})
			p, err := parseClaudeLine([]byte(`{"type":"result","subtype":"success","is_error":true,"terminal_reason":"api_error",` + tc.result + `,"session_id":"s"}`))
			if err != nil {
				t.Fatal(err)
			}
			r.observe(conv.ID, p)
			if c, _ := store.Get(conv.ID); c.Health.AuthFailed != tc.want {
				t.Errorf("health = %+v", c.Health)
			}
			p, _ = parseClaudeLine([]byte(`{"type":"result","subtype":"success","is_error":false,"terminal_reason":"completed","session_id":"s"}`))
			r.observe(conv.ID, p)
			if c, _ := store.Get(conv.ID); c.Health.AuthFailed {
				t.Error("a clean turn left auth_failed set")
			}
		})
	}
}
