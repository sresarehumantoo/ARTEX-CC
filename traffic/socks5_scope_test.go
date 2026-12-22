package traffic

import (
	"strings"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
)

// A SOCKS5 CONNECT is checked against the scope before it is dialed: under
// block one outside it is refused with "connection not allowed by ruleset"
// and never reaches the target, under alert it is relayed and flagged, and
// its artex.tcp record carries the scope fields either way.
func TestSOCKS5EgressPolicy(t *testing.T) {
	target := echoServer(t)
	port := target[strings.LastIndex(target, ":")+1:]
	counted, accepts := listen(t)

	for _, policy := range []EgressPolicy{EgressBlock, EgressAlert} {
		tr := openTestTraffic(t)
		rec := &streamRecorder{}
		tr.SetAudit(rec)
		tr.SetScope(scopeOf("localhost"))
		tr.SetEgressPolicy(policy, nil)
		proxy := startSOCKS5(t, tr, SOCKS5Config{})

		c, rep := socksConnect(t, proxy, "localhost:"+port, "", "")
		if rep != socks5RepSuccess {
			t.Fatalf("%s: in-scope CONNECT = %#x", policy, rep)
		}
		echo(t, c, "ping")
		c.Close()
		ev := rec.wait(t, audit.StreamTarget, audit.EventTCP, 1)[0]
		wantScopeAttrs(t, string(policy)+" in-scope record", ev.Attrs, true, destTarget, actionObserve, "localhost")

		before := accepts.Load()
		c, rep = socksConnect(t, proxy, counted, "", "")
		alerts := rec.wait(t, audit.StreamTarget, audit.EventAlert, 1)
		if len(alerts) != 1 || alerts[0].Attrs["security_rule.name"] != "scope.out" {
			t.Fatalf("%s: alerts = %v, want one scope.out", policy, alerts)
		}
		if policy == EgressBlock {
			if rep != socks5RepNotAllowed {
				t.Errorf("block: out-of-scope CONNECT = %#x, want %#x", rep, socks5RepNotAllowed)
			}
			if n := accepts.Load() - before; n != 0 {
				t.Errorf("block: the out-of-scope target got %d connections", n)
			}
			wantScopeAttrs(t, "block alert", alerts[0].Attrs, false, destOther, actionBlock, "")
			if n := rec.count(audit.StreamTarget); n != 2 {
				t.Errorf("block: %d target events, want the in-scope record and the alert", n)
			}
			continue
		}
		if rep != socks5RepSuccess {
			t.Fatalf("alert: out-of-scope CONNECT = %#x, want success", rep)
		}
		c.Close()
		wantScopeAttrs(t, "alert alert", alerts[0].Attrs, false, destOther, actionFlag, "")
		ev = rec.wait(t, audit.StreamTarget, audit.EventTCP, 2)[1]
		wantScopeAttrs(t, "alert out-of-scope record", ev.Attrs, false, destOther, actionFlag, "")
		if n := accepts.Load() - before; n != 1 {
			t.Errorf("alert: the out-of-scope target got %d connections, want 1", n)
		}
	}
}

// An Anthropic host is relayed under block without a scope check.
func TestSOCKS5EgressNeverChecksAnthropic(t *testing.T) {
	target := echoServer(t)
	tr := openTestTraffic(t)
	rec := &streamRecorder{}
	tr.SetAudit(rec)
	if err := tr.SetAnthropic(AnthropicConfig{Hosts: []string{target}}); err != nil {
		t.Fatal(err)
	}
	tr.SetScope(scopeOf("in.example"))
	tr.SetEgressPolicy(EgressBlock, nil)
	proxy := startSOCKS5(t, tr, SOCKS5Config{})

	c, rep := socksConnect(t, proxy, target, "", "")
	if rep != socks5RepSuccess {
		t.Fatalf("CONNECT to an Anthropic host = %#x, want success", rep)
	}
	echo(t, c, "ping")
	c.Close()
	ev := rec.wait(t, audit.StreamAnthropic, audit.EventTCP, 1)[0]
	if _, ok := ev.Attrs["artex.in_scope"]; ok {
		t.Errorf("Anthropic record carries scope fields: %v", ev.Attrs)
	}
	if n := rec.count(audit.StreamTarget); n != 0 {
		t.Errorf("%d target events, want none", n)
	}
}

func (r *streamRecorder) count(stream audit.Stream) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events[stream])
}
