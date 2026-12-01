package main

import (
	"context"
	"strings"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func TestSetupExecEgressRefusesWhatItCannotConfine(t *testing.T) {
	noScope := func(context.Context) ([]tools.ScopeRule, error) { return nil, nil }
	dropped := tools.ExecConfig{Drop: true, UID: 10001, GID: 10001}
	for _, tc := range []struct {
		mode  string
		ec    tools.ExecConfig
		proxy bool
		want  string
	}{
		{"", tools.ExecConfig{}, false, ""},
		{"off", tools.ExecConfig{}, false, ""},
		{"bogus", dropped, true, "must be off, proxy or scope"},
		{"scope", tools.ExecConfig{}, true, "executor uids"},
		{"proxy", dropped, false, "--proxy"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("ARTEX_EXEC_EGRESS", tc.mode)
			remove, err := setupExecEgress(context.Background(), tc.ec, tc.proxy, noScope)
			if remove != nil {
				t.Fatal("expected no firewall")
			}
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}
