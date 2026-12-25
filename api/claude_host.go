package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	HostClaudeSignedIn  = "signed_in"
	HostClaudeSignedOut = "signed_out"
	HostClaudeUnknown   = "unknown"

	// Reasons for HostClaudeUnknown.
	hostClaudeNoBinary    = "no_binary"
	hostClaudeCheckFailed = "check_failed"
	// hostClaudeEnv: claude reports no login, but the server's environment
	// configures a gateway, profile or other credential.
	hostClaudeEnv = "environment"

	hostClaudeStatusTTL = 30 * time.Second
)

// HostClaudeStatus is what claude auth status reports for the host account.
// Signed in means a credential is present: the CLI does not check it with
// Anthropic.
type HostClaudeStatus struct {
	State            string `json:"state"`
	Reason           string `json:"reason,omitempty"`
	AuthMethod       string `json:"auth_method,omitempty"`
	APIProvider      string `json:"api_provider,omitempty"`
	Email            string `json:"email,omitempty"`
	OrgName          string `json:"org_name,omitempty"`
	SubscriptionType string `json:"subscription_type,omitempty"`
	CheckedAt        string `json:"checked_at"`
}

// hostClaudeCheck is one run of claude auth status, shared by everyone who
// asks while it runs. finished and status may be read once done is closed.
type hostClaudeCheck struct {
	started  time.Time
	finished time.Time
	status   HostClaudeStatus
	done     chan struct{}
}

type hostClaudeCache struct {
	mu  sync.Mutex
	cur *hostClaudeCheck
}

// usable reports whether a finished check answers a request made at asked: a
// forced one needs a check started since, any other a recent one.
func (c *hostClaudeCheck) usable(asked time.Time, force bool) bool {
	if force {
		return !c.started.Before(asked)
	}
	return asked.Sub(c.finished) < hostClaudeStatusTTL
}

// get returns a usable check's status, joining the one that runs or starting
// one with check when there is none.
func (h *hostClaudeCache) get(ctx context.Context, force bool, check func(context.Context) HostClaudeStatus) (HostClaudeStatus, error) {
	asked := time.Now()
	for {
		h.mu.Lock()
		c := h.cur
		if c == nil || (isClosed(c.done) && !c.usable(asked, force)) {
			c = &hostClaudeCheck{started: time.Now(), done: make(chan struct{})}
			h.cur = c
			go c.run(context.WithoutCancel(ctx), check)
		}
		h.mu.Unlock()
		select {
		case <-c.done:
			if c.usable(asked, force) {
				return c.status, nil
			}
		case <-ctx.Done():
			return HostClaudeStatus{}, ctx.Err()
		}
	}
}

// run must not be canceled with the request that started it, since others may
// be waiting for the result too.
func (c *hostClaudeCheck) run(ctx context.Context, check func(context.Context) HostClaudeStatus) {
	ctx, cancel := context.WithTimeout(ctx, claudeStatusTimeout)
	defer cancel()
	c.status = check(ctx)
	c.finished = time.Now()
	close(c.done)
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// hostCredentialVars configure a way to reach Claude other than a login. With
// one set, no login is not a reason to ask for a sign-in, even when claude
// does not count it as a credential.
var hostCredentialVars = []string{
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_AUTH_TOKEN",
	"CLAUDE_CODE_OAUTH_TOKEN",
	"ANTHROPIC_BASE_URL",
	"ANTHROPIC_CUSTOM_HEADERS",
	"ANTHROPIC_PROFILE",
	"ANTHROPIC_FEDERATION_RULE_ID",
	"ANTHROPIC_IDENTITY_TOKEN",
	"ANTHROPIC_IDENTITY_TOKEN_FILE",
	"CLAUDE_CODE_USE_BEDROCK",
	"CLAUDE_CODE_USE_VERTEX",
	"CLAUDE_CODE_USE_FOUNDRY",
	"CLAUDE_CODE_USE_GATEWAY",
}

func hasHostCredentialVar(env []string) bool {
	return slices.ContainsFunc(env, func(kv string) bool {
		name, value, _ := strings.Cut(kv, "=")
		return value != "" && value != "0" && value != "false" && slices.Contains(hostCredentialVars, name)
	})
}

// checkHostClaude runs claude auth status as a host conversation would run
// claude: the server's environment, and only the settings sources the runner
// loads, since a key helper in a source it leaves out does not count.
func checkHostClaude(ctx context.Context, claudeBin, settingSources string) HostClaudeStatus {
	st := HostClaudeStatus{State: HostClaudeUnknown, CheckedAt: time.Now().UTC().Format(time.RFC3339)}
	if _, err := exec.LookPath(claudeBin); err != nil {
		st.Reason = hostClaudeNoBinary
		return st
	}
	env := WithoutProxyEnv(os.Environ())
	cmd := exec.CommandContext(ctx, claudeBin, "--setting-sources", settingSources, "auth", "status", "--json") //nolint:gosec // claudeBin is the operator's --claude-bin setting
	cmd.Env = env
	setProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = time.Second
	out, runErr := cmd.Output()
	var res struct {
		claudeAuthStatus
		LoggedIn    *bool  `json:"loggedIn"`
		APIProvider string `json:"apiProvider"`
	}
	// claude exits 1 when signed out, so the output decides, not the error.
	if err := json.Unmarshal(out, &res); err != nil || res.LoggedIn == nil {
		slog.Warn("claude auth status failed for the host login", "err", runErr)
		st.Reason = hostClaudeCheckFailed
		return st
	}
	if !*res.LoggedIn {
		if hasHostCredentialVar(env) {
			st.Reason = hostClaudeEnv
			return st
		}
		st.State = HostClaudeSignedOut
		return st
	}
	st.State = HostClaudeSignedIn
	st.AuthMethod, st.APIProvider = res.AuthMethod, res.APIProvider
	st.Email, st.OrgName, st.SubscriptionType = res.Email, res.OrgName, res.SubscriptionType
	return st
}

func (a *API) writeHostClaudeStatus(w http.ResponseWriter, r *http.Request, force bool) {
	bin, sources := a.claudeBin, ""
	if rn, ok := a.runner.(*Runner); ok {
		bin, sources = rn.claudeBin, rn.settingSources()
	}
	st, err := a.hostClaude.get(r.Context(), force, func(ctx context.Context) HostClaudeStatus {
		return checkHostClaude(ctx, bin, sources)
	})
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *API) handleHostClaudeStatus(w http.ResponseWriter, r *http.Request) {
	a.writeHostClaudeStatus(w, r, false)
}

func (a *API) handleRefreshHostClaude(w http.ResponseWriter, r *http.Request) {
	a.writeHostClaudeStatus(w, r, true)
}
