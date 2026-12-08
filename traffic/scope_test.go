package traffic

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

func scopeOf(hosts ...string) ScopeFunc {
	return func(host string) (bool, string) {
		if slices.Contains(hosts, host) {
			return true, host
		}
		return false, ""
	}
}

func countingTarget(t *testing.T, tls bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		_, _ = w.Write([]byte("ok"))
	})
	srv := httptest.NewUnstartedServer(h)
	if tls {
		srv.StartTLS()
	} else {
		srv.Start()
	}
	t.Cleanup(srv.Close)
	return srv, &n
}

func scopeAlerts(fa *fakeAuditor) []audit.Event {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	var out []audit.Event
	for _, ev := range fa.events {
		if ev.Name == audit.EventAlert && ev.Attrs["security_rule.name"] == "scope.out" {
			out = append(out, ev)
		}
	}
	return out
}

func wantScopeAttrs(t *testing.T, what string, attrs map[string]any, in bool, class, action, rule string) {
	t.Helper()
	if attrs["artex.in_scope"] != in || attrs["artex.destination_class"] != class || attrs["artex.policy_action"] != action {
		t.Errorf("%s: in_scope=%v class=%v action=%v, want %v %s %s", what, attrs["artex.in_scope"], attrs["artex.destination_class"], attrs["artex.policy_action"], in, class, action)
	}
	if got, _ := attrs["artex.scope_rule"].(string); got != rule {
		t.Errorf("%s: scope_rule = %q, want %q", what, got, rule)
	}
}

func TestParseEgressPolicy(t *testing.T) {
	for in, want := range map[string]EgressPolicy{"": EgressAlert, "alert": EgressAlert, " Block ": EgressBlock, "OBSERVE": EgressObserve} {
		if got, err := ParseEgressPolicy(in); got != want || err != nil {
			t.Errorf("ParseEgressPolicy(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	if _, err := ParseEgressPolicy("deny"); err == nil {
		t.Error("ParseEgressPolicy accepted deny")
	}
}

func TestEgressAllowList(t *testing.T) {
	got, err := EgressAllowList(" proxy.golang.org, *.pypi.org  oob.example:8443\n")
	if err != nil || !slices.Equal(got, []string{"proxy.golang.org", "*.pypi.org", "oob.example:8443"}) {
		t.Errorf("list = %q, %v", got, err)
	}
	path := filepath.Join(t.TempDir(), "allow.txt")
	if err := os.WriteFile(path, []byte("# registries\nregistry.npmjs.org # npm\n\n203.0.113.7, *.oob.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = EgressAllowList(path)
	if err != nil || !slices.Equal(got, []string{"registry.npmjs.org", "203.0.113.7", "*.oob.example"}) {
		t.Errorf("file = %q, %v", got, err)
	}
	if _, err := EgressAllowList(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing file was accepted")
	}
	for _, bad := range []string{"10.0.0.0/8", "a.*.example", "https://x.example/"} {
		path := filepath.Join(t.TempDir(), "bad.txt")
		_ = os.WriteFile(path, []byte(bad), 0o600)
		if _, err := EgressAllowList(path); err == nil {
			t.Errorf("entry %q was accepted", bad)
		}
	}
}

// Out of scope under the default policy: allowed, recorded with the scope
// fields, and alerted.
func TestEgressAlertByDefault(t *testing.T) {
	target, hits := countingTarget(t, false)
	tr, fa := startTaggedProxy(t)
	tr.SetScope(scopeOf("in.example"))

	if code := get(t, taggedClient(t, tr, "chat/a"), target.URL+"/x"); code != http.StatusOK || hits.Load() != 1 {
		t.Fatalf("out-of-scope GET = %d with %d hits, want 200 reaching the target", code, hits.Load())
	}
	ev := fa.wait(t, audit.EventHTTP, 1)[0]
	wantScopeAttrs(t, "http event", ev.Attrs, false, destOther, actionFlag, "")
	alerts := scopeAlerts(fa)
	if len(alerts) != 1 {
		t.Fatalf("%d scope.out alerts, want 1", len(alerts))
	}
	a := alerts[0].Attrs
	wantScopeAttrs(t, "alert", a, false, destOther, actionFlag, "")
	if a["server.address"] != "127.0.0.1" || a["artex.identity"] != "chat/a" || a["artex.alert.severity"] != "warning" {
		t.Errorf("alert attrs = %v", a)
	}
}

func TestEgressBlock(t *testing.T) {
	plain, plainHits := countingTarget(t, false)
	tlsTarget, tlsHits := countingTarget(t, true)
	tr, fa := startTaggedProxy(t)
	tr.SetScope(scopeOf("in.example"))
	tr.SetEgressPolicy(EgressBlock, nil)
	client := proxyClient(t, tr)

	res, err := client.Get(plain.URL + "/x")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || strings.TrimSpace(string(body)) != egressBlockedMessage {
		t.Errorf("blocked GET = %d %q, want 403 %q", res.StatusCode, body, egressBlockedMessage)
	}
	if res, err := client.Get(tlsTarget.URL + "/x"); err == nil {
		res.Body.Close()
		t.Error("blocked CONNECT succeeded")
	}
	if plainHits.Load() != 0 || tlsHits.Load() != 0 {
		t.Errorf("blocked requests reached the targets: plain %d, tls %d", plainHits.Load(), tlsHits.Load())
	}
	alerts := scopeAlerts(fa)
	if len(alerts) != 2 {
		t.Fatalf("%d scope.out alerts, want one per blocked request", len(alerts))
	}
	for _, al := range alerts {
		wantScopeAttrs(t, "alert", al.Attrs, false, destOther, actionBlock, "")
		if !strings.HasSuffix(al.Body, ", blocked") {
			t.Errorf("alert reason %q does not say it was blocked", al.Body)
		}
	}
	if n := fa.count(audit.EventHTTP); n != 0 {
		t.Errorf("%d http events for blocked requests, want none", n)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodConnect, "http://203.0.113.9:443", nil)
	req.Host = "203.0.113.9:443"
	if ok, _ := tr.admitConnect(rec, req); ok || rec.Code != http.StatusForbidden || strings.TrimSpace(rec.Body.String()) != egressBlockedMessage {
		t.Errorf("CONNECT to an out-of-scope IP = %v %d %q, want refused with 403", ok, rec.Code, rec.Body.String())
	}
}

// Requests inside an intercepted tunnel go where the CONNECT said, so only
// the CONNECT raises the alert.
func TestEgressTunnelAlertsOnce(t *testing.T) {
	target, hits := countingTarget(t, true)
	tr, fa := startTaggedProxy(t)
	tr.SetScope(scopeOf("in.example"))
	client := taggedClient(t, tr, "chat/a")

	for range 3 {
		if code := get(t, client, target.URL+"/x"); code != http.StatusOK {
			t.Fatalf("GET = %d", code)
		}
	}
	if hits.Load() != 3 {
		t.Fatalf("%d hits, want 3", hits.Load())
	}
	for _, ev := range fa.wait(t, audit.EventHTTP, 3) {
		wantScopeAttrs(t, "http event", ev.Attrs, false, destOther, actionFlag, "")
	}
	if n := len(scopeAlerts(fa)); n != 1 {
		t.Errorf("%d scope.out alerts for one tunnel, want 1", n)
	}
}

func TestEgressAllowListNeverFlagged(t *testing.T) {
	target, hits := countingTarget(t, false)
	tr, fa := startTaggedProxy(t)
	tr.SetScope(scopeOf("in.example"))
	tr.SetEgressPolicy(EgressBlock, []string{"127.0.0.1"})

	if code := get(t, proxyClient(t, tr), target.URL+"/x"); code != http.StatusOK || hits.Load() != 1 {
		t.Fatalf("allow-listed GET = %d with %d hits, want 200", code, hits.Load())
	}
	ev := fa.wait(t, audit.EventHTTP, 1)[0]
	wantScopeAttrs(t, "http event", ev.Attrs, false, destInfra, actionObserve, "")
	if n := len(scopeAlerts(fa)); n != 0 {
		t.Errorf("%d scope.out alerts for an allow-listed host, want none", n)
	}
}

func TestEgressObserveAndInScope(t *testing.T) {
	target, _ := countingTarget(t, false)
	tr, fa := startTaggedProxy(t)
	tr.SetScope(scopeOf("in.example"))
	tr.SetEgressPolicy(EgressObserve, nil)
	client := proxyClient(t, tr)

	if code := get(t, client, target.URL+"/x"); code != http.StatusOK {
		t.Fatalf("observed GET = %d", code)
	}
	wantScopeAttrs(t, "observed", fa.wait(t, audit.EventHTTP, 1)[0].Attrs, false, destOther, actionObserve, "")

	tr.SetScope(scopeOf("127.0.0.1"))
	tr.SetEgressPolicy(EgressBlock, nil)
	if code := get(t, client, target.URL+"/x"); code != http.StatusOK {
		t.Fatalf("in-scope GET under block = %d", code)
	}
	wantScopeAttrs(t, "in scope", fa.wait(t, audit.EventHTTP, 2)[1].Attrs, true, destTarget, actionObserve, "127.0.0.1")
	if n := len(scopeAlerts(fa)); n != 0 {
		t.Errorf("%d scope.out alerts, want none", n)
	}
}

// A new scope applies to the next request, without restarting the proxy.
func TestEgressScopeChangeApplies(t *testing.T) {
	target, hits := countingTarget(t, false)
	tr, _ := startTaggedProxy(t)
	tr.SetEgressPolicy(EgressBlock, nil)
	client := proxyClient(t, tr)

	if code := get(t, client, target.URL); code != http.StatusOK {
		t.Errorf("without a scope GET = %d, want 200", code)
	}
	tr.SetScope(scopeOf("in.example"))
	if code := get(t, client, target.URL); code != http.StatusForbidden {
		t.Errorf("out of scope GET = %d, want 403", code)
	}
	tr.SetScope(scopeOf("127.0.0.1"))
	if code := get(t, client, target.URL); code != http.StatusOK {
		t.Errorf("after the scope changed GET = %d, want 200", code)
	}
	if hits.Load() != 2 {
		t.Errorf("%d hits, want 2", hits.Load())
	}
}

func TestEgressNeverChecksAnthropic(t *testing.T) {
	tr := &Traffic{}
	fa := &fakeAuditor{}
	tr.SetAudit(fa)
	tr.SetScope(scopeOf("in.example"))
	tr.SetEgressPolicy(EgressBlock, nil)

	f := &mproxy.Flow{Request: &mproxy.Request{Method: http.MethodPost, URL: &url.URL{Scheme: "https", Host: "api.anthropic.com", Path: "/v1/messages"}}}
	if tr.blockEgress(f) || f.Response != nil {
		t.Error("blocked a request to an Anthropic host")
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodConnect, "http://api.anthropic.com:443", nil)
	req.Host = "api.anthropic.com:443"
	if ok, err := tr.admitConnect(rec, req); !ok || err != nil {
		t.Errorf("CONNECT to an Anthropic host refused: %d %v", rec.Code, err)
	}
	if n := len(scopeAlerts(fa)); n != 0 {
		t.Errorf("%d scope.out alerts for Anthropic hosts, want none", n)
	}
	other := &mproxy.Flow{Request: &mproxy.Request{Method: http.MethodGet, URL: &url.URL{Scheme: "http", Host: "evil.example"}}}
	if !tr.blockEgress(other) || other.Response.StatusCode != http.StatusForbidden {
		t.Error("a request to another host was not blocked")
	}
}
