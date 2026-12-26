package traffic

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
)

// nearScopeOf is scopeOf that also reports which of its hosts shares a
// registered domain with one that is out of scope.
func nearScopeOf(hosts ...string) ScopeFunc {
	in := scopeOf(hosts...)
	return func(host string) ScopeCheck {
		c := in(host)
		for _, h := range hosts {
			if d := audit.RegisteredDomain(h); !c.InScope && c.Near == "" && d != "" && d == audit.RegisteredDomain(host) {
				c.Near = h
			}
		}
		return c
	}
}

func claimed(label string) Attribution {
	valid := true
	return Attribution{Identity: label, TagValid: &valid, ClientAddr: "127.0.0.1"}
}

func TestNearMissByRegisteredDomain(t *testing.T) {
	for _, tc := range []struct{ host, severity, reason string }{
		{"cdn.example.co.uk", "notice", "cdn.example.co.uk is outside the scope; it shares example.co.uk with the scope entry app.example.co.uk"},
		{"CDN.Example.co.uk.", "notice", "CDN.Example.co.uk. is outside the scope; it shares example.co.uk with the scope entry app.example.co.uk"},
		{"other.co.uk", "warning", "other.co.uk is outside the scope"},
		{"example.co.uk.evil.test", "warning", "example.co.uk.evil.test is outside the scope"},
		{"203.0.113.9", "warning", "203.0.113.9 is outside the scope"},
	} {
		tr := &Traffic{}
		fa := &fakeAuditor{}
		tr.SetAudit(fa)
		tr.SetScope(nearScopeOf("app.example.co.uk"))
		tr.checkEgress(tc.host, 443, claimed("chat/a"))
		tr.SetEgressPolicy(EgressBlock, nil)
		if v := tr.checkEgress(tc.host, 443, claimed("chat/a")); v.action != actionBlock {
			t.Errorf("%s: action = %s under block", tc.host, v.action)
		}
		alerts := scopeAlerts(fa)
		if len(alerts) != 2 {
			t.Fatalf("%s: %d alerts, want 2", tc.host, len(alerts))
		}
		blocked := strings.Replace(tc.reason, "outside the scope", "outside the scope, blocked", 1)
		for i, want := range []string{tc.reason, blocked} {
			if a := alerts[i]; a.Attrs["artex.alert.severity"] != tc.severity || a.Body != want {
				t.Errorf("%s: %v %q, want %s %q", tc.host, a.Attrs["artex.alert.severity"], a.Body, tc.severity, want)
			}
		}
	}
}

// A near miss is still a scope.out: with a large upload it is as high as an
// unrelated host's.
func TestNearMissCorrelatesWithBodyLarge(t *testing.T) {
	target, _ := countingTarget(t, false)
	tr, _, sink := exfilLog(t)
	tr.SetScope(func(string) ScopeCheck { return ScopeCheck{Near: "app.example.test"} })
	client := taggedClient(t, tr, "chat/a")
	for range 3 {
		post(t, client, target.URL, bytes.NewReader(make([]byte, largeBody+1)))
	}
	if got := ruleSeverities(sink.written()); got != "scope.out=notice body.large=high scope.out=high" {
		t.Errorf("written: %s", got)
	}
}
