package traffic

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// openAt opens the store in dir with an engagement whose scope is hosts and
// returns the auditor its alerts go to.
func openAt(t *testing.T, dir string, engagement int64, hosts ...string) (*Traffic, *fakeAuditor) {
	t.Helper()
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	fa := &fakeAuditor{}
	tr.SetAudit(fa)
	tr.SetScope(nearScopeOf(engagement, hosts...))
	return tr, fa
}

// settle waits until the alerts of the requests so far are written: the worker
// takes its jobs under wmu and holds it until it is done with them.
func settle(tr *Traffic) {
	for {
		tr.domains.mu.Lock()
		n := len(tr.domains.jobs)
		tr.domains.mu.Unlock()
		if n == 0 {
			tr.wmu.Lock()
			tr.wmu.Unlock() //nolint:staticcheck // only waits
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func newDomains(tr *Traffic, fa *fakeAuditor) string {
	settle(tr)
	return raisedDomains(fa)
}

func raisedDomains(fa *fakeAuditor) string {
	var out []string
	for _, ev := range alertsOf(fa, "domain.new") {
		out = append(out, fmt.Sprint(ev.Attrs["artex.registered_domain"]))
	}
	return strings.Join(out, " ")
}

func TestDomainNew(t *testing.T) {
	hosts := []string{
		"app.example.co.uk", "WWW.Example.co.uk.", "example.co.uk", "one.github.io", "two.github.io",
		"github.io", "co.uk", "intranet", "203.0.113.9", "2001:db8::1", "infra.test",
	}
	tr, fa := openAt(t, t.TempDir(), 1, hosts...)
	tr.SetEgressPolicy(EgressAlert, []string{"infra.test"})
	for range 2 {
		for _, h := range append(hosts, "cdn.example.co.uk", "evil.test") {
			tr.checkEgress(h, 443, claimed("chat/a"))
		}
	}
	if got := newDomains(tr, fa); got != "example.co.uk one.github.io two.github.io" {
		t.Fatalf("domain.new for %q", got)
	}
	a := alertsOf(fa, "domain.new")[0]
	if a.Attrs["artex.alert.severity"] != "info" || a.Attrs["artex.in_scope"] != true || a.Attrs["artex.identity"] != "chat/a" || a.Body != "first request to example.co.uk in this engagement" {
		t.Errorf("alert = %q %v", a.Body, a.Attrs)
	}
	if got := severities(scopeAlerts(fa)); got != "cdn.example.co.uk=notice evil.test=warning cdn.example.co.uk=notice evil.test=warning" {
		t.Errorf("out of scope: %s", got)
	}

	// An out-of-scope request does not use up the domain's domain.new.
	tr.SetScope(nearScopeOf(1, "evil.test"))
	tr.checkEgress("evil.test", 443, claimed("chat/a"))
	if got := newDomains(tr, fa); got != "example.co.uk one.github.io two.github.io evil.test" {
		t.Errorf("once in scope: %q", got)
	}
}

func TestDomainNewWithoutEngagement(t *testing.T) {
	tr, fa := openAt(t, t.TempDir(), 0, "app.example.test")
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	tr.SetScope(nil)
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	if got := newDomains(tr, fa); got != "" {
		t.Errorf("domain.new for %q", got)
	}
}

func TestDomainNewPerPolicy(t *testing.T) {
	for _, tc := range []struct {
		policy EgressPolicy
		open   bool
		want   string
	}{
		{EgressAlert, false, "example.test"},
		{EgressObserve, false, "example.test"},
		{EgressBlock, false, "example.test"},
		{EgressAlert, true, "example.test other.test"},
		{EgressBlock, true, ""},
	} {
		tr, fa := openAt(t, t.TempDir(), 1, "app.example.test")
		if tc.open {
			tr.SetScope(func(string) ScopeCheck { return ScopeCheck{InScope: true, Open: true, Engagement: 1} })
		}
		tr.SetEgressPolicy(tc.policy, nil)
		tr.checkEgress("app.example.test", 443, claimed("chat/a"))
		tr.checkEgress("app.other.test", 443, claimed("chat/a"))
		if got := newDomains(tr, fa); got != tc.want {
			t.Errorf("%s, open scope %v: domain.new for %q, want %q", tc.policy, tc.open, got, tc.want)
		}
	}
}

// The check covers plain-HTTP requests and CONNECTs, except to an Anthropic
// host.
func TestDomainNewAtProxy(t *testing.T) {
	tr, fa := openAt(t, t.TempDir(), 1)
	tr.SetScope(func(string) ScopeCheck { return ScopeCheck{InScope: true, Open: true, Engagement: 1} })
	for _, h := range []string{"a.plain.test", "b.plain.test", "api.anthropic.com"} {
		tr.gateRequest(&mproxy.Flow{Request: &mproxy.Request{Method: http.MethodGet, URL: &url.URL{Scheme: "http", Host: h, Path: "/"}}})
	}
	for _, h := range []string{"a.tunnel.test:443", "api.anthropic.com:443"} {
		req := httptest.NewRequest(http.MethodConnect, h, nil)
		if ok, err := tr.admitConnect(httptest.NewRecorder(), req); !ok {
			t.Fatal(err)
		}
	}
	if got := newDomains(tr, fa); got != "plain.test tunnel.test" {
		t.Errorf("domain.new for %q", got)
	}
}

func TestDomainNewSurvivesRestartAndClear(t *testing.T) {
	dir := t.TempDir()
	tr, fa := openAt(t, dir, 1, "app.example.test", "app.other.test")
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	if got := newDomains(tr, fa); got != "example.test" {
		t.Fatalf("domain.new for %q", got)
	}

	other, fb := openAt(t, dir, 1, "app.example.test") // another process on the data directory
	other.checkEgress("app.example.test", 443, claimed("chat/a"))
	if got := newDomains(other, fb); got != "" {
		t.Errorf("a second process raised %q", got)
	}
	other.Close()

	seedExchangeAt(t, tr, "1-1", "app.example.test", http.MethodGet, "/", "https://app.example.test/", 200, "", 0, 0, "", nil, "", nil, 1)
	if p, err := tr.Prune(context.Background(), time.Now(), func(context.Context) ([]string, error) { return nil, nil }, false); err != nil || p.Exchanges != 1 {
		t.Fatalf("Prune = %+v, %v", p, err)
	}
	if _, _, err := tr.DeleteAll(); err != nil {
		t.Fatal(err)
	}
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	tr.Close()

	tr, fa = openAt(t, dir, 1, "app.example.test", "app.other.test")
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	tr.checkEgress("app.other.test", 443, claimed("chat/a"))
	if got := newDomains(tr, fa); got != "other.test" {
		t.Errorf("after traffic_clear and a restart: domain.new for %q", got)
	}
}

func TestDomainNewAfterUpgrade(t *testing.T) {
	dir := t.TempDir()
	tr, _ := openAt(t, dir, 1)
	seedExchange(t, tr, "1-1", "App.Example.test", http.MethodGet, "/", "https://app.example.test/", 200, "", 0, 0, "", nil, "", nil)
	seedExchange(t, tr, "1-2", "10.0.0.1", http.MethodGet, "/", "https://10.0.0.1/", 200, "", 0, 0, "", nil, "", nil)
	if _, err := tr.RecordRawTCPStream(RawTCPCapture{Host: "ssh.tcp.test", Port: 22, StartedAt: time.Now(), EndedAt: time.Now()}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`DROP TABLE seen_domains`); err != nil {
		t.Fatal(err)
	}
	tr.Close()

	for _, engagement := range []int64{1, 2} {
		tr, fa := openAt(t, dir, engagement, "www.example.test", "ssh.tcp.test", "app.fresh.test")
		for _, h := range []string{"www.example.test", "ssh.tcp.test", "app.fresh.test"} {
			tr.checkEgress(h, 443, claimed("chat/a"))
		}
		if got := newDomains(tr, fa); got != "fresh.test" {
			t.Errorf("engagement %d: domain.new for %q, want only the one not in the old traffic", engagement, got)
		}
		tr.Close()
	}
}

// The audit log's own deduplication must not fold the second engagement's
// alert into the first one's.
func TestDomainNewAfterSwitch(t *testing.T) {
	tr, _ := openAt(t, t.TempDir(), 1, "app.example.test")
	_, log, sink := scopeOutLog(t)
	tr.SetAudit(log)
	a := claimed("chat/a")
	tr.checkEgress("app.example.test", 443, a)
	tr.SetScope(func(string) ScopeCheck { return ScopeCheck{Stale: true} })
	tr.checkEgress("app.example.test", 443, a)
	for _, engagement := range []int64{2, 1, 2} {
		tr.SetScope(nearScopeOf(engagement, "app.example.test"))
		tr.checkEgress("app.example.test", 443, a)
	}
	settle(tr)
	if got := ruleSeverities(sink.written()); got != "domain.new=info domain.new=info" {
		t.Errorf("raised %s, want one for each engagement", got)
	}
}

// With its table gone a lookup fails, which raises the alert rather than lose
// it, so silence shows that a known domain is not looked up.
func TestDomainNewLooksUpOnce(t *testing.T) {
	tr, fa := openAt(t, t.TempDir(), 1, "app.example.test", "app.other.test")
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	settle(tr)
	if _, err := tr.db.Exec(`DROP TABLE seen_domains`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		tr.checkEgress("app.example.test", 443, claimed("chat/a"))
		tr.checkEgress("app.other.test", 443, claimed("chat/a"))
	}
	if got := newDomains(tr, fa); got != "example.test other.test" {
		t.Errorf("domain.new for %q", got)
	}
}

func TestKnownDomainsAreBounded(t *testing.T) {
	tr, fa := openAt(t, t.TempDir(), 1, "app.example.test", "app.other.test")
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	settle(tr)
	for i := range maxKnownDomains - 1 {
		tr.domains.known[engagementDomain{1, strconv.Itoa(i)}] = struct{}{}
	}
	tr.checkEgress("app.other.test", 443, claimed("chat/a"))
	settle(tr)
	if n := len(tr.domains.known); n != 1 {
		t.Errorf("%d domains in memory, want it to start over", n)
	}
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	if got := newDomains(tr, fa); got != "example.test other.test" {
		t.Errorf("a forgotten domain was raised again: %q", got)
	}
}

// A clear or a prune can hold the store for minutes. The request goes out
// meanwhile, and its alert follows with the time of the request.
func TestDomainNewDoesNotHoldRequests(t *testing.T) {
	defer func(l func(context.Context, string, string) ([]netip.Addr, error)) { lookupNetIP = l }(lookupNetIP)
	lookupNetIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	tr, fa := openAt(t, t.TempDir(), 1, "app.example.test", "app.socks.test")
	tr.SetRefusals(&Refusals{})
	proxy := startSOCKS5(t, tr, SOCKS5Config{})

	tr.wmu.Lock()
	release := sync.OnceFunc(tr.wmu.Unlock)
	defer release()
	checked := make(chan struct{})
	go func() {
		defer close(checked)
		tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	}()
	select {
	case <-checked:
	case <-time.After(5 * time.Second):
		t.Fatal("checkEgress waited for the store")
	}
	_, rep := socksConnect(t, proxy, "app.socks.test:22", "", "")
	answered := time.Now()
	raised := raisedDomains(fa)
	release()
	if rep != socks5RepHostUnreachable {
		t.Errorf("CONNECT = %#x, want it to reach the lookup", rep)
	}
	if raised != "" {
		t.Errorf("raised %q without looking the domains up", raised)
	}
	if got := newDomains(tr, fa); got != "example.test socks.test" {
		t.Fatalf("once the store was free: domain.new for %q", got)
	}
	for _, a := range alertsOf(fa, "domain.new") {
		if a.Time.IsZero() || a.Time.After(answered) {
			t.Errorf("%v alert is of %v, want the time of the request, before %v", a.Attrs["server.address"], a.Time, answered)
		}
	}
}

func TestDomainNewQueueIsBounded(t *testing.T) {
	var logs strings.Builder
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	tr, fa := openAt(t, t.TempDir(), 1)
	tr.SetScope(func(string) ScopeCheck { return ScopeCheck{InScope: true, Open: true, Engagement: 1} })
	const over = 3
	tr.wmu.Lock()
	for i := range maxQueuedDomains + over {
		tr.checkEgress(fmt.Sprintf("app.d%d.test", i), 443, claimed("chat/a"))
	}
	direct := len(alertsOf(fa, "domain.new"))
	warned := strings.Count(logs.String(), "cannot queue more new domains")
	tr.wmu.Unlock()
	settle(tr)
	if n := len(alertsOf(fa, "domain.new")); direct != over || n != maxQueuedDomains+over {
		t.Errorf("%d alerts while the store was busy and %d in all, want %d and %d", direct, n, over, maxQueuedDomains+over)
	}
	if warned != 1 {
		t.Errorf("logged the full queue %d times, want once", warned)
	}
	tr.checkEgress(strings.Repeat("a.", maxHostLen/2)+"long.test", 443, claimed("chat/a"))
	settle(tr)
	if n := len(alertsOf(fa, "domain.new")); n != maxQueuedDomains+over {
		t.Error("kept a host longer than a name can be")
	}
}

func TestDomainNewCloseFinishesTheQueue(t *testing.T) {
	dir := t.TempDir()
	tr, fa := openAt(t, dir, 1, "app.example.test")
	tr.domains.close()
	q := &domainQueue{t: tr, exited: make(chan struct{})}
	q.cond = sync.NewCond(&q.mu)
	tr.domains = q
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	q.closed = true
	q.run() // a worker that gets to run only once Close has been called
	tr.Close()
	if got := raisedDomains(fa); got != "example.test" {
		t.Errorf("domain.new for %q", got)
	}
	tr, fa = openAt(t, dir, 1, "app.example.test")
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	if got := newDomains(tr, fa); got != "" {
		t.Errorf("raised %q again after a clean stop", got)
	}
}

func TestDomainNewCloseWithBusyStore(t *testing.T) {
	dir := t.TempDir()
	tr, fa := openAt(t, dir, 1, "app.example.test", "app.late.test")
	tr.domains.closeWait = 100 * time.Millisecond // for the worker to reach the lock
	tr.wmu.Lock()
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		tr.domains.close()
	}()
	fa.wait(t, audit.EventAlert, 1)
	tr.checkEgress("app.late.test", 443, claimed("chat/a"))
	if got := raisedDomains(fa); got != "example.test late.test" {
		t.Errorf("while the store was busy: domain.new for %q", got)
	}
	<-closed // with the store still busy
	tr.wmu.Unlock()
	tr.Close()
	if got := raisedDomains(fa); got != "example.test late.test" {
		t.Errorf("after close: domain.new for %q", got)
	}
}

type blockingAuditor struct {
	fakeAuditor
	entered, release chan struct{}
}

func (a *blockingAuditor) Alert(s audit.Stream, al audit.Alert) error {
	if al.Domain == "first.test" {
		close(a.entered)
		<-a.release
	}
	return a.fakeAuditor.Alert(s, al)
}

// The worker uses the database for the jobs it took, so Close must not close
// it under them, whatever else is queued.
func TestDomainNewCloseWaitsForTheWorker(t *testing.T) {
	tr, _ := openAt(t, t.TempDir(), 1, "app.first.test", "app.second.test")
	fa := &blockingAuditor{entered: make(chan struct{}), release: make(chan struct{})}
	tr.SetAudit(fa)
	tr.domains.closeWait = 0
	tr.checkEgress("app.first.test", 443, claimed("chat/a"))
	<-fa.entered
	tr.checkEgress("app.second.test", 443, claimed("chat/a"))
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		tr.Close()
	}()
	fa.wait(t, audit.EventAlert, 1)
	select {
	case <-closed:
		t.Error("Close returned while the worker was handling a domain")
	case <-time.After(50 * time.Millisecond):
	}
	close(fa.release)
	<-closed
	select {
	case <-tr.domains.exited:
	default:
		t.Error("Close left the worker running")
	}
	if got := raisedDomains(&fa.fakeAuditor); got != "second.test first.test" {
		t.Errorf("domain.new for %q", got)
	}
}

type brokenAuditor struct{ fakeAuditor }

func (*brokenAuditor) Alert(audit.Stream, audit.Alert) error { return errors.New("disk full") }

// A domain counts as seen once its alert is written, not before.
func TestDomainNewRepeatsAnAlertThatWasNotWritten(t *testing.T) {
	dir := t.TempDir()
	tr, _ := openAt(t, dir, 1, "app.example.test")
	tr.SetAudit(&brokenAuditor{})
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	tr.Close()
	tr, fa := openAt(t, dir, 1, "app.example.test")
	tr.checkEgress("app.example.test", 443, claimed("chat/a"))
	if got := newDomains(tr, fa); got != "example.test" {
		t.Errorf("domain.new for %q", got)
	}
}

func TestDomainNewConcurrent(t *testing.T) {
	tr, fa := openAt(t, t.TempDir(), 1, "app.example.test")
	done := make(chan struct{})
	for range 8 {
		go func() {
			tr.checkEgress("app.example.test", 443, claimed("chat/a"))
			done <- struct{}{}
		}()
	}
	for range 8 {
		<-done
	}
	if got := newDomains(tr, fa); got != "example.test" {
		t.Errorf("domain.new for %q", got)
	}
}
