package api

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	"github.com/SREsAreHumanToo/ARTEX-CC/audit/schematest"
)

func TestClaudeLoginEventsMatchSchema(t *testing.T) {
	dir := t.TempDir()
	log, err := audit.Open(audit.Options{
		Dir:       dir,
		Resource:  audit.Resource{ServiceVersion: schematest.ServiceVersion, InstanceID: schematest.InstanceID, EngagementID: 7},
		Heartbeat: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	a := &claudeLoginAuditor{emit: log, mode: ClaudeLoginLocal}

	a.started(ClaudeLoginStatus{
		ID:    "abc123",
		State: ClaudeLoginStarting,
		Label: "work",
	}, ClaudeLoginClaudeAI)

	a.completed(ClaudeLoginStatus{
		ID:    "abc123",
		State: ClaudeLoginSucceeded,
		Label: "work",
		Account: &ClaudeAccount{
			ID:    "work",
			Label: "work",
			Kind:  ClaudeAccountLogin,
		},
	}, ClaudeLoginClaudeAI, 42*time.Second)

	a.completed(ClaudeLoginStatus{
		ID:    "def456",
		State: ClaudeLoginFailed,
		Label: "test",
		Error: "claude auth login failed: exit status 1",
	}, ClaudeLoginConsole, 5*time.Second)

	a.completed(ClaudeLoginStatus{
		ID:    "ghi789",
		State: ClaudeLoginFailed,
		Label: "test2",
		Error: "the sign-in was not finished within 5m0s",
	}, ClaudeLoginSSO, 5*time.Minute)

	a.completed(ClaudeLoginStatus{
		ID:    "jkl012",
		State: ClaudeLoginCanceled,
		Label: "test3",
	}, ClaudeLoginClaudeAI, 30*time.Second)

	a.removed(ClaudeAccount{
		ID:    "old-account",
		Label: "old",
		Kind:  ClaudeAccountLogin,
	})

	a.removed(ClaudeAccount{
		ID:    "api-account",
		Label: "staging-key",
		Kind:  ClaudeAccountAPIKey,
	})

	lines := schematest.ReadLines(t, filepath.Join(dir, "agent.jsonl"), 7)
	schematest.Check(t, audit.EventClaudeLogin, lines)
}
