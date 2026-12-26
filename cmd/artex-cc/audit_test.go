package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	"github.com/SREsAreHumanToo/ARTEX-CC/traffic"
)

func TestOpenAuditDirPrecedence(t *testing.T) {
	data := t.TempDir()
	env := filepath.Join(t.TempDir(), "env-audit")
	flagDir := filepath.Join(t.TempDir(), "flag-audit")
	cases := []struct {
		name, flag, env, want string
	}{
		{"default", "", "", filepath.Join(data, "audit")},
		{"env", "", env, env},
		{"flag wins", flagDir, env, flagDir},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ARTEX_AUDIT_DIR", tc.env)
			l, err := openAudit(tc.flag, data, 3)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			if l.Dir() != tc.want {
				t.Errorf("dir %s, want %s", l.Dir(), tc.want)
			}
			for _, name := range []string{"target.jsonl", "agent.jsonl", "anthropic.jsonl"} {
				if _, err := os.Stat(filepath.Join(tc.want, name)); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

func TestOpenAuditRejectsBadHeartbeat(t *testing.T) {
	t.Setenv("ARTEX_AUDIT_HEARTBEAT", "10ms")
	if _, err := openAudit(t.TempDir(), t.TempDir(), 0); err == nil {
		t.Error("a heartbeat under 1s was accepted")
	}
}

func TestOpenAuditRejectsBadRetention(t *testing.T) {
	t.Setenv("ARTEX_AUDIT_RETENTION_TARGET", "a week")
	if _, err := openAudit(t.TempDir(), t.TempDir(), 0); err == nil {
		t.Error("an unparsable retention was accepted")
	}
}

func TestOpenAuditCorrelatesExfil(t *testing.T) {
	dir := t.TempDir()
	l, err := openAudit(dir, t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range traffic.ExfilCorrelation.Signals {
		if err := l.Alert(audit.StreamTarget, audit.Alert{Rule: audit.Rule{Name: rule}, Severity: audit.AlertWarning, Identity: "chat/a"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "target.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"artex.alert.correlation":"exfil.out_of_scope_body"`) {
		t.Errorf("no correlated alert in %s", b)
	}
}
