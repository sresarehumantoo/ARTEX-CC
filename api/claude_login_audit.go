package api

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

type claudeLoginAuditor struct {
	emit tools.AuditEmitter
	mode string
}

func (a *claudeLoginAuditor) started(st ClaudeLoginStatus, method string) {
	if a == nil || a.emit == nil {
		return
	}
	attrs := map[string]any{
		"artex.claude_login.label":   st.Label,
		"artex.claude_login.method":  method,
		"artex.claude_login.mode":    a.mode,
		"artex.claude_login.outcome": "started",
	}
	ev := audit.Event{
		Severity: audit.SeverityInfo,
		Name:     audit.EventClaudeLogin,
		Body:     "claude sign-in started",
		Attrs:    attrs,
	}
	if err := a.emit.Emit(audit.StreamAgent, ev); err != nil {
		slog.Warn("could not record claude login start in the audit log", "err", err)
	}
}

func (a *claudeLoginAuditor) completed(st ClaudeLoginStatus, method string, dur time.Duration) {
	if a == nil || a.emit == nil {
		return
	}
	outcome := claudeLoginOutcome(st.State, st.Error)
	sev := audit.SeverityInfo
	if outcome == "failure" || outcome == "timeout" {
		sev = audit.SeverityWarn
	}
	attrs := map[string]any{
		"artex.claude_login.label":   st.Label,
		"artex.claude_login.method":  method,
		"artex.claude_login.mode":    a.mode,
		"artex.claude_login.outcome": outcome,
		"artex.duration_ns":          dur.Nanoseconds(),
	}
	if st.Account != nil {
		attrs["artex.claude_login.account_id"] = st.Account.ID
		attrs["artex.claude_login.kind"] = st.Account.Kind
	}
	if st.Error != "" {
		attrs["error.message"] = st.Error
	}
	body := "claude sign-in " + outcome
	ev := audit.Event{
		Severity: sev,
		Name:     audit.EventClaudeLogin,
		Body:     body,
		Attrs:    attrs,
	}
	if err := a.emit.Emit(audit.StreamAgent, ev); err != nil {
		slog.Warn("could not record claude login outcome in the audit log", "err", err)
	}
}

func (a *claudeLoginAuditor) removed(acct ClaudeAccount) {
	if a == nil || a.emit == nil {
		return
	}
	attrs := map[string]any{
		"artex.claude_login.account_id": acct.ID,
		"artex.claude_login.label":      acct.Label,
		"artex.claude_login.kind":       acct.Kind,
		"artex.claude_login.outcome":    "removed",
	}
	ev := audit.Event{
		Severity: audit.SeverityInfo,
		Name:     audit.EventClaudeLogin,
		Body:     "claude account removed",
		Attrs:    attrs,
	}
	if err := a.emit.Emit(audit.StreamAgent, ev); err != nil {
		slog.Warn("could not record claude account removal in the audit log", "err", err)
	}
}

// watchCompletion polls the login status until the sign-in finishes, then
// emits the completion event. It runs as a goroutine started by the API
// handlers.
func (a *claudeLoginAuditor) watchCompletion(ctx context.Context, logins ClaudeLogins, loginID, method string, start time.Time) {
	if a == nil || a.emit == nil {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	timeout := time.After(10 * time.Minute)
	for {
		select {
		case <-ticker.C:
			st, err := logins.Status(ctx)
			if err != nil || st.ID != loginID {
				return
			}
			if !st.Active() {
				a.completed(st, method, time.Since(start))
				return
			}
		case <-timeout:
			return
		}
	}
}

func claudeLoginOutcome(state, errMsg string) string {
	switch state {
	case ClaudeLoginSucceeded:
		return "success"
	case ClaudeLoginFailed:
		if strings.Contains(errMsg, "not finished within") {
			return "timeout"
		}
		return "failure"
	case ClaudeLoginCanceled:
		return "canceled"
	default:
		return state
	}
}
