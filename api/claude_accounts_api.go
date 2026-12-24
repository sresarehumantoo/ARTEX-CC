package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
)

var ErrClaudeAccountInUse = errors.New("claude account in use")

func (a *API) registerClaudeAccountRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/claude/accounts", a.handleListClaudeAccounts)
	mux.HandleFunc("POST /api/claude/accounts", a.handleCreateClaudeAccount)
	mux.HandleFunc("GET /api/claude/accounts/host", a.handleHostClaudeStatus)
	mux.HandleFunc("POST /api/claude/accounts/host/refresh", a.handleRefreshHostClaude)
	mux.HandleFunc("DELETE /api/claude/accounts/{id}", a.handleDeleteClaudeAccount)
	mux.HandleFunc("POST /api/claude/accounts/{id}/refresh", a.handleRefreshClaudeAccount)
	mux.HandleFunc("GET /api/claude/login", a.handleClaudeLoginStatus)
	mux.HandleFunc("POST /api/claude/login", a.handleStartClaudeLogin)
	mux.HandleFunc("POST /api/claude/login/{id}/cancel", a.handleCancelClaudeLogin)
}

type claudeAccountsResponse struct {
	Accounts []ClaudeAccount `json:"accounts"`
	// Encrypted says new API keys are stored encrypted under
	// ARTEX_CREDENTIAL_KEY.
	Encrypted bool `json:"encrypted"`
}

// createClaudeAccountRequest adds an api_key account. Login accounts are
// added by a sign-in in the real claude binary, from the CLI or the
// /api/claude/login routes.
type createClaudeAccountRequest struct {
	Label  string `json:"label"`
	APIKey string `json:"api_key"`
}

func writeClaudeAccountError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrClaudeAccountNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrClaudeAccountInUse):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (a *API) handleListClaudeAccounts(w http.ResponseWriter, r *http.Request) {
	accounts, err := a.accounts.List()
	if err != nil {
		writeClaudeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, claudeAccountsResponse{Accounts: accounts, Encrypted: a.accounts.Encrypted()})
}

func (a *API) handleCreateClaudeAccount(w http.ResponseWriter, r *http.Request) {
	var req createClaudeAccountRequest
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if _, err := validateClaudeAccountLabel(req.Label); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := validateAPIKey(req.APIKey); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	acct, err := a.accounts.Create(req.Label, ClaudeAccountAPIKey)
	if err != nil {
		writeClaudeAccountError(w, err)
		return
	}
	if err := a.accounts.SetAPIKey(acct.ID, req.APIKey); err != nil {
		a.accounts.Remove(acct.ID) //nolint:errcheck
		writeClaudeAccountError(w, err)
		return
	}
	if checked, err := a.accounts.CheckStatus(r.Context(), a.claudeBin, acct.ID); err == nil {
		acct = checked
	} else if got, err := a.accounts.Get(acct.ID); err == nil {
		acct = got
	}
	writeJSON(w, http.StatusCreated, acct)
}

func (a *API) handleDeleteClaudeAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	acct, err := a.accounts.Get(id)
	if err != nil {
		writeClaudeAccountError(w, err)
		return
	}
	running := func(c Conversation) bool { return a.runner != nil && a.runner.Running(c.ID) }
	if err := a.claudeAccountRemovable(id, running); err != nil {
		writeClaudeAccountError(w, err)
		return
	}
	if err := a.accounts.Logout(r.Context(), a.claudeBin, id); err != nil {
		slog.Warn("claude auth logout failed; removing the account anyway", "account", id, "err", err)
	}
	if err := a.accounts.Remove(id); err != nil {
		writeClaudeAccountError(w, err)
		return
	}
	a.loginAudit.removed(acct)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) handleRefreshClaudeAccount(w http.ResponseWriter, r *http.Request) {
	acct, err := a.accounts.CheckStatus(r.Context(), a.claudeBin, r.PathValue("id"))
	if err != nil {
		writeClaudeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

// claudeAccountRemovable refuses to remove the default account and one a
// running conversation uses, since its process reads the account's files.
func (a *API) claudeAccountRemovable(id string, running func(Conversation) bool) error {
	if a.llmSettings().DefaultAccount == id {
		return fmt.Errorf("%w: it is the default account in LLM settings; choose another default first", ErrClaudeAccountInUse)
	}
	convs, err := a.chat.List()
	if err != nil {
		return err
	}
	for _, c := range convs {
		if c.AccountID == id && running(c) {
			return fmt.Errorf("%w: conversation %q is running on it; stop it first", ErrClaudeAccountInUse, c.Title)
		}
	}
	return nil
}

// CheckClaudeAccountRemovable is the CLI's check before removing an account.
// It cannot ask a running serve, so a conversation counts as running by the
// status stored with it.
func CheckClaudeAccountRemovable(dataDir, id string) error {
	if _, err := os.Stat(dataDir); err != nil {
		return err
	}
	a := &API{files: NewFileStore(dataDir)}
	a.chat = NewChatStore(a.files)
	return a.claudeAccountRemovable(id, func(c Conversation) bool { return c.Status == ChatStatusRunning })
}

// resolveClaudeAccount maps a requested account to what a conversation
// stores: empty for the host account, the id for an account that exists.
func (a *API) resolveClaudeAccount(id string) (string, error) {
	if id == "" || id == HostClaudeAccount {
		return "", nil
	}
	if _, err := a.accounts.Get(id); err != nil {
		return "", fmt.Errorf("claude account %s: %w", id, err)
	}
	return id, nil
}
