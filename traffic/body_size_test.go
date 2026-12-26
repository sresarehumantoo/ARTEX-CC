package traffic

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
)

func TestSOCKS5Exfil(t *testing.T) {
	target := echoServer(t)
	tr := openTestTraffic(t)
	rec := &streamRecorder{}
	tr.SetAudit(rec)
	tr.SetExfilHosts(exfilHosts(t, "127.0.0.1"))
	tr.SetScope(scopeOf("localhost"))
	proxy := startSOCKS5(t, tr, SOCKS5Config{MaxBytesPerDir: 4})
	send := func(host string, size int) {
		t.Helper()
		c, rep := socksConnect(t, proxy, strings.Replace(target, "127.0.0.1", host, 1), "", "")
		if rep != socks5RepSuccess {
			t.Fatalf("CONNECT = %#x", rep)
		}
		echo(t, c, strings.Repeat("S", size))
		c.Close()
	}
	rules := func(n int) (got []string) {
		t.Helper()
		rec.wait(t, audit.StreamTarget, audit.EventTCP, n)
		time.Sleep(50 * time.Millisecond)
		rec.mu.Lock()
		defer rec.mu.Unlock()
		for _, ev := range rec.events[audit.StreamTarget] {
			if ev.Name == audit.EventAlert {
				got = append(got, ev.Attrs["security_rule.name"].(string))
			}
		}
		return got
	}
	send("localhost", largeBody+1)
	if got := rules(1); len(got) != 0 {
		t.Fatalf("an in-scope stream raised %q", got)
	}
	send("127.0.0.1", largeBody)
	if got := strings.Join(rules(2), " "); got != "scope.out dest.exfil" {
		t.Fatalf("a small stream raised %q", got)
	}
	send("127.0.0.1", largeBody+1)
	if got := strings.Join(rules(3), " "); got != "scope.out dest.exfil scope.out dest.exfil body.large" {
		t.Fatalf("a large stream raised %q", got)
	}
	events := rec.wait(t, audit.StreamTarget, audit.EventAlert, 5)
	if n := events[4].Attrs["artex.tcp.bytes_sent"]; n != int64(largeBody+1) {
		t.Errorf("artex.tcp.bytes_sent = %v", n)
	}
}

// The alert does not wait for the connection to close, so a receiver that
// holds it open cannot delay it or keep it from being correlated.
func TestSOCKS5BodyLargeWhileOpen(t *testing.T) {
	target := echoServer(t)
	tr, log, sink := exfilLog(t)
	proxy := startSOCKS5(t, tr, SOCKS5Config{})
	mac, _ := MintProxyTag(testTagKey, "chat/a")
	c, rep := socksConnect(t, proxy, target, "chat/a", mac)
	if rep != socks5RepSuccess {
		t.Fatalf("CONNECT = %#x", rep)
	}
	echo(t, c, strings.Repeat("S", largeBody))
	if got := ruleSeverities(sink.written()); got != "scope.out=warning" {
		t.Fatalf("at the threshold: %s", got)
	}
	echo(t, c, "S")
	if got := ruleSeverities(sink.written()); got != "scope.out=warning body.large=high" {
		t.Fatalf("past the threshold, still open: %s", got)
	}
	echo(t, c, strings.Repeat("S", largeBody))
	c.Close()
	time.Sleep(50 * time.Millisecond)
	if err := log.Close(); err != nil { // writes any repeat it counted
		t.Fatal(err)
	}
	if n := len(sink.written()); n != 2 {
		t.Errorf("%d alerts after more bytes and the close, want 2", n)
	}
}

func TestExfilCorrelationWindow(t *testing.T) {
	_, log, sink := exfilLog(t)
	start := time.Now()
	for id, gap := range map[string]time.Duration{"chat/in": 5 * time.Minute, "chat/out": 5*time.Minute + time.Second} {
		for _, a := range []audit.Alert{
			{Rule: scopeOutRule, Time: start},
			{Rule: bodyLargeRule, Time: start.Add(gap)},
		} {
			a.Severity, a.Identity = audit.AlertWarning, id
			if err := log.Alert(audit.StreamTarget, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, ev := range sink.written() {
		want := "warning"
		if ev.Attrs["security_rule.name"] == "body.large" && ev.Attrs["artex.identity"] == "chat/in" {
			want = "high"
		}
		if got := ev.Attrs["artex.alert.severity"]; got != want {
			t.Errorf("%v of %v is %v, want %s", ev.Attrs["security_rule.name"], ev.Attrs["artex.identity"], got, want)
		}
	}
}

func TestBodyLarge(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/big" {
			_, _ = w.Write(make([]byte, libraryStreamBody+1))
		}
	}))
	t.Cleanup(big.Close)
	secure := httptest.NewTLSServer(big.Config.Handler)
	t.Cleanup(secure.Close)
	body := func(n int) io.Reader { return bytes.NewReader(bytes.Repeat([]byte("S"), n)) }
	// Hides the length, so the request is chunked.
	chunked := func(n int) io.Reader { return io.MultiReader(body(n)) }
	for _, tc := range []struct {
		name  string
		url   string
		body  io.Reader
		allow []string
		scope ScopeFunc
		want  int64
	}{
		{"at the threshold", big.URL, body(largeBody), nil, scopeOf("in.example"), 0},
		{"over it", big.URL, body(largeBody + 1), nil, scopeOf("in.example"), largeBody + 1},
		{"in a tunnel", secure.URL, body(largeBody + 1), nil, scopeOf("in.example"), largeBody + 1},
		{"chunked", big.URL, chunked(largeBody + 1), nil, scopeOf("in.example"), largeBody + 1},
		{"too large to record", big.URL, body(libraryStreamBody + 9), nil, scopeOf("in.example"), libraryStreamBody + 9},
		{"too large to record, chunked", big.URL, chunked(libraryStreamBody + 9), nil, scopeOf("in.example"), libraryStreamBody},
		{"response too large to record", big.URL + "/big", body(largeBody + 1), nil, scopeOf("in.example"), largeBody + 1},
		{"in scope", big.URL, body(largeBody + 1), nil, scopeOf("127.0.0.1"), 0},
		{"allow-listed", big.URL, body(largeBody + 1), []string{"127.0.0.1"}, scopeOf("in.example"), 0},
		{"no scope", big.URL, body(largeBody + 1), nil, nil, 0},
	} {
		tr, fa := startTaggedProxy(t)
		tr.SetEgressPolicy(EgressAlert, tc.allow)
		tr.SetScope(tc.scope)
		if code := post(t, taggedClient(t, tr, "chat/a"), tc.url, tc.body); code != http.StatusOK {
			t.Fatalf("%s: POST = %d", tc.name, code)
		}
		alerts := alertsOf(fa, "body.large")
		if tc.want == 0 {
			if len(alerts) != 0 {
				t.Errorf("%s: %d body.large alerts, want none", tc.name, len(alerts))
			}
			continue
		}
		if len(alerts) != 1 {
			t.Errorf("%s: %d body.large alerts, want 1", tc.name, len(alerts))
			continue
		}
		a := alerts[0]
		if a.Attrs["http.request.body.size"] != tc.want || a.Attrs["artex.alert.severity"] != "warning" {
			t.Errorf("%s: alert %v, want size %d", tc.name, a.Attrs, tc.want)
		}
		if b, _ := json.Marshal(a); strings.Contains(string(b), "SSS") {
			t.Errorf("%s: alert holds the body", tc.name)
		}
	}
}

func exfilLog(t *testing.T) (*Traffic, *audit.Log, *scopeOutSink) {
	t.Helper()
	sink := &scopeOutSink{}
	log, err := audit.Open(audit.Options{Dir: t.TempDir(), Heartbeat: time.Hour, Sinks: []audit.Sink{sink}, Correlations: []audit.Correlation{ExfilCorrelation}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	tr := startProxy(t)
	tr.SetTagKey(testTagKey)
	tr.SetAudit(log)
	tr.SetScope(scopeOf("in.example"))
	return tr, log, sink
}

func ruleSeverities(evs []audit.Event) string {
	var out []string
	for _, ev := range evs {
		out = append(out, ev.Attrs["security_rule.name"].(string)+"="+ev.Attrs["artex.alert.severity"].(string))
	}
	return strings.Join(out, " ")
}

// A large body to an out-of-scope host is high at once, since the request's
// own scope.out came first. The next scope.out completes the pair too and is
// written once more for its higher severity; after that repeats only count.
func TestBodyLargeCorrelatesWithScopeOut(t *testing.T) {
	target, _ := countingTarget(t, false)
	tr, log, sink := exfilLog(t)
	client := taggedClient(t, tr, "chat/a")
	for range 4 {
		post(t, client, target.URL, bytes.NewReader(make([]byte, largeBody+1)))
	}
	if got := ruleSeverities(sink.written()); got != "scope.out=warning body.large=high scope.out=high" {
		t.Errorf("written at once: %s", got)
	}
	if c := sink.written()[1].Attrs["artex.alert.correlation"]; c != ExfilCorrelation.Name {
		t.Errorf("correlation = %v", c)
	}
	if post(t, taggedClient(t, tr, "chat/b"), target.URL, nil); !strings.HasSuffix(ruleSeverities(sink.written()), " scope.out=warning") {
		t.Errorf("another identity's scope.out was raised: %s", ruleSeverities(sink.written()))
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	last := map[string]any{}
	for _, ev := range sink.written() {
		if ev.Attrs["artex.identity"] == "chat/a" {
			last[ev.Attrs["security_rule.name"].(string)] = ev.Attrs["artex.alert.count"]
		}
	}
	if last["scope.out"] != int64(4) || last["body.large"] != int64(4) {
		t.Errorf("counts on close = %v, want 4 each", last)
	}
}

func TestDestExfilIsDeduplicated(t *testing.T) {
	target, _ := countingTarget(t, true)
	tr, log, sink := exfilLog(t)
	tr.SetExfilHosts(exfilHosts(t, "127.0.0.1"))
	client := taggedClient(t, tr, "chat/a")
	client.Transport.(*http.Transport).DisableKeepAlives = true // a tunnel per request
	for range 3 {
		get(t, client, target.URL)
	}
	if got := ruleSeverities(sink.written()); got != "scope.out=warning dest.exfil=high" {
		t.Errorf("written at once: %s", got)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	for _, ev := range sink.written()[2:] {
		if ev.Attrs["artex.alert.count"] != int64(3) {
			t.Errorf("%v counted %v, want one per tunnel", ev.Attrs["security_rule.name"], ev.Attrs["artex.alert.count"])
		}
	}
}
