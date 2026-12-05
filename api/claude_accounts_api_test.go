package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newAccountsTestServer(t *testing.T, runner *mockRunner) (*httptest.Server, *API) {
	t.Helper()
	bin := writeFakeClaude(t, `echo '{"loggedIn":true,"authMethod":"api_key"}'`+"\n")
	a := New(&mockStore{}, nil, 1, 1, WithDataDir(t.TempDir()), WithRunner(runner), WithClaudeBin(bin))
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	return srv, a
}

func TestClaudeAccountRoutes(t *testing.T) {
	runner := newMockRunner(true)
	srv, a := newAccountsTestServer(t, runner)

	resp, body := doJSON(t, "POST", srv.URL+"/api/claude/accounts", createClaudeAccountRequest{Label: "Console", APIKey: "sk-ant-api03-route"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d: %s", resp.StatusCode, body)
	}
	var acct ClaudeAccount
	json.Unmarshal(body, &acct)
	if acct.ID != "console" || acct.Kind != ClaudeAccountAPIKey || !acct.LoggedIn || acct.AuthMethod != "api_key" {
		t.Errorf("created %+v", acct)
	}
	for _, bad := range []createClaudeAccountRequest{{Label: "x"}, {APIKey: "sk-ant-x"}, {Label: "x", APIKey: "a b"}} {
		if resp, body := doJSON(t, "POST", srv.URL+"/api/claude/accounts", bad); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("create %+v = %d: %s", bad, resp.StatusCode, body)
		}
	}

	resp, body = doJSON(t, "GET", srv.URL+"/api/claude/accounts", nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "sk-ant") {
		t.Fatalf("list = %d: %s", resp.StatusCode, body)
	}
	var list claudeAccountsResponse
	json.Unmarshal(body, &list)
	if len(list.Accounts) != 1 || list.Encrypted {
		t.Errorf("list = %+v", list)
	}

	if resp, body := doJSON(t, "POST", srv.URL+"/api/claude/accounts/console/refresh", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("refresh = %d: %s", resp.StatusCode, body)
	}
	if resp, _ := doJSON(t, "POST", srv.URL+"/api/claude/accounts/nope/refresh", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("refresh missing = %d", resp.StatusCode)
	}

	resp, body = doJSON(t, "POST", srv.URL+"/api/conversations", CreateConversationRequest{AccountID: "console"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create conversation = %d: %s", resp.StatusCode, body)
	}
	var conv Conversation
	json.Unmarshal(body, &conv)
	if conv.AccountID != "console" {
		t.Errorf("conversation account = %q", conv.AccountID)
	}

	runner.mu.Lock()
	runner.running[conv.ID] = true
	runner.mu.Unlock()
	if resp, body := doJSON(t, "DELETE", srv.URL+"/api/claude/accounts/console", nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("delete while running = %d: %s", resp.StatusCode, body)
	}
	runner.mu.Lock()
	delete(runner.running, conv.ID)
	runner.mu.Unlock()

	if resp, body := doJSON(t, "PUT", srv.URL+"/api/llm/settings", map[string]any{"default_account": "console"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("set default = %d: %s", resp.StatusCode, body)
	}
	if resp, body := doJSON(t, "DELETE", srv.URL+"/api/claude/accounts/console", nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("delete the default = %d: %s", resp.StatusCode, body)
	}
	if err := CheckClaudeAccountRemovable(a.files.root, "console"); !errors.Is(err, ErrClaudeAccountInUse) {
		t.Errorf("CLI check on the default = %v", err)
	}
	if resp, body := doJSON(t, "PUT", srv.URL+"/api/llm/settings", map[string]any{"default_account": "host"}); resp.StatusCode != http.StatusOK || a.llmSettings().DefaultAccount != "" {
		t.Fatalf("reset default = %d: %s", resp.StatusCode, body)
	}
	if resp, body := doJSON(t, "DELETE", srv.URL+"/api/claude/accounts/console", nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("delete = %d: %s", resp.StatusCode, body)
	}
	if resp, _ := doJSON(t, "DELETE", srv.URL+"/api/claude/accounts/console", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("delete again = %d", resp.StatusCode)
	}
}

func TestConversationAccountRules(t *testing.T) {
	runner := newMockRunner(true)
	srv, a := newAccountsTestServer(t, runner)
	for _, label := range []string{"one", "two"} {
		if _, err := a.accounts.Create(label, ClaudeAccountLogin); err != nil {
			t.Fatal(err)
		}
	}
	create := func(account string) (int, Conversation) {
		resp, body := doJSON(t, "POST", srv.URL+"/api/conversations", CreateConversationRequest{AccountID: account})
		var c Conversation
		json.Unmarshal(body, &c)
		return resp.StatusCode, c
	}
	if code, c := create("host"); code != http.StatusCreated || c.AccountID != "" {
		t.Errorf("host = %d %q", code, c.AccountID)
	}
	if code, _ := create("missing"); code != http.StatusBadRequest {
		t.Errorf("missing account = %d", code)
	}
	if resp, body := doJSON(t, "PUT", srv.URL+"/api/llm/settings", map[string]any{"default_account": "missing"}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing default = %d: %s", resp.StatusCode, body)
	}
	if resp, body := doJSON(t, "PUT", srv.URL+"/api/llm/settings", map[string]any{"default_account": "two"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("set default = %d: %s", resp.StatusCode, body)
	}
	code, c := create("")
	if code != http.StatusCreated || c.AccountID != "two" {
		t.Fatalf("default account = %d %q", code, c.AccountID)
	}

	patch := func(account string) int {
		resp, _ := doJSON(t, "PATCH", srv.URL+"/api/conversations/"+c.ID, UpdateConversationRequest{AccountID: &account})
		return resp.StatusCode
	}
	if code := patch("one"); code != http.StatusOK {
		t.Errorf("change before a session = %d", code)
	}
	if code := patch("missing"); code != http.StatusBadRequest {
		t.Errorf("change to a missing account = %d", code)
	}
	runner.mu.Lock()
	runner.running[c.ID] = true
	runner.mu.Unlock()
	if code := patch("two"); code != http.StatusConflict {
		t.Errorf("change while running = %d", code)
	}
	if code := patch("one"); code != http.StatusOK {
		t.Errorf("same account while running = %d", code)
	}
	runner.mu.Lock()
	delete(runner.running, c.ID)
	runner.mu.Unlock()
	if _, err := a.chat.Update(c.ID, func(c *Conversation) { c.SessionID = "sess" }); err != nil {
		t.Fatal(err)
	}
	if code := patch("host"); code != http.StatusConflict {
		t.Errorf("change after a session = %d", code)
	}
	got, _ := a.chat.Get(c.ID)
	if got.AccountID != "one" {
		t.Errorf("account = %q, want one", got.AccountID)
	}
	title := "renamed"
	if resp, _ := doJSON(t, "PATCH", srv.URL+"/api/conversations/"+c.ID, UpdateConversationRequest{Title: &title}); resp.StatusCode != http.StatusOK {
		t.Errorf("rename after a session = %d", resp.StatusCode)
	}

	if err := a.accounts.Remove("one"); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.startErr = ErrClaudeAccountNotFound
	runner.mu.Unlock()
	if resp, body := doJSON(t, "POST", srv.URL+"/api/conversations/"+c.ID+"/messages", SendMessageRequest{Message: "hi"}); resp.StatusCode != http.StatusConflict {
		t.Errorf("send on a removed account = %d: %s", resp.StatusCode, body)
	}
}
