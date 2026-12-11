package audit

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestNoDedupWritesEveryAlert(t *testing.T) {
	l, sink, _ := openDetect(t, Options{})
	for _, host := range []string{"a.test", "b.test"} {
		if err := l.Alert(StreamAgent, Alert{Rule: ruleOut, Severity: AlertHigh, Reason: host, NoDedup: true}); err != nil {
			t.Fatal(err)
		}
	}
	got := sink.alerts()
	if len(got) != 2 || got[0].Body != "a.test" || got[1].Body != "b.test" || got[1].Attrs["artex.alert.count"] != int64(2) {
		t.Fatalf("got %d alerts", len(got))
	}
}

func TestAlertKeysAreCapped(t *testing.T) {
	l, sink, _ := openDetect(t, Options{})
	l.detect.mu.Lock()
	for i := range maxAlertKeys {
		l.detect.states[alertKey{"scope.out", "", fmt.Sprintf("d%d.test", i), ""}] = &alertState{}
	}
	l.detect.mu.Unlock()
	for range 2 {
		if err := l.Alert(StreamTarget, Alert{Rule: ruleOut, Severity: AlertWarning, Reason: "out", Domain: "new.test"}); err != nil {
			t.Fatal(err)
		}
	}
	got := sink.alerts()
	if len(got) != 2 || got[1].Attrs["artex.alert.count"] != int64(1) {
		t.Fatalf("got %d alerts past the cap", len(got))
	}
	l.detect.mu.Lock()
	defer l.detect.mu.Unlock()
	if n := len(l.detect.states); n != maxAlertKeys {
		t.Errorf("%d keys tracked, want %d", n, maxAlertKeys)
	}
}

func TestFineKeysFallBackToCoarseVariant(t *testing.T) {
	l, sink, clock := openDetect(t, Options{})
	raise := func(id, variant, host string) {
		t.Helper()
		a := Alert{Rule: ruleOut, Severity: AlertWarning, Reason: host, Identity: id, Variant: variant, CoarseVariant: "flag", Host: host}
		if err := l.Alert(StreamTarget, a); err != nil {
			t.Fatal(err)
		}
	}
	for i := range maxFineKeys + 100 {
		raise("ops/a", fmt.Sprintf("flag\x00net%d", i), fmt.Sprintf("10.%d.%d.1", i>>8, i&255))
	}
	if n := len(sink.alerts()); n != maxFineKeys+1 {
		t.Fatalf("%d alerts written, want %d fine keys and one coarse", n, maxFineKeys+1)
	}
	raise("ops/b", "flag\x00net-new", "10.200.0.1")
	raise("ops/b", "flag\x00net-new", "10.200.0.2")
	got := sink.alerts()
	if len(got) != maxFineKeys+2 || got[len(got)-1].Body != "10.200.0.1" {
		t.Fatalf("another identity past the cap: %d alerts", len(got))
	}
	l.detect.mu.Lock()
	keys := len(l.detect.states)
	l.detect.mu.Unlock()
	if keys != maxFineKeys+2 {
		t.Errorf("%d keys tracked, want %d", keys, maxFineKeys+2)
	}

	clock.add(DedupWindow)
	l.flushAlerts(false)
	coarse := sink.alerts()[maxFineKeys+2:]
	if len(coarse) != 2 || coarse[0].Attrs["artex.alert.distinct_hosts"] != coarse[0].Attrs["artex.alert.count"] {
		t.Fatalf("coarse summaries %d", len(coarse))
	}
	clock.add(DedupWindow)
	l.flushAlerts(false)
	l.detect.mu.Lock()
	keys, fine := len(l.detect.states), l.detect.fine[ruleOut.Name]
	l.detect.mu.Unlock()
	if keys != 0 || fine != 0 {
		t.Fatalf("after two idle windows %d keys and %d fine keys remain", keys, fine)
	}
	n := len(sink.alerts())
	raise("ops/a", "flag\x00net-later", "10.250.0.1")
	raise("ops/a", "flag\x00net-later2", "10.251.0.1")
	if got := len(sink.alerts()); got != n+2 {
		t.Errorf("fine keys freed by the flush: %d alerts, want %d", got, n+2)
	}
}

func TestCorrelationSightingsAreCapped(t *testing.T) {
	corr := Correlation{Name: "c", Signals: []string{"scope.out", "body.large"}, Window: 5 * time.Minute, Severity: AlertHigh}
	l, _, _ := openDetect(t, Options{Correlations: []Correlation{corr}})
	l.detect.mu.Lock()
	for i := range maxAlertKeys {
		l.detect.seen[fmt.Sprintf("id%d", i)] = map[string]sighting{}
	}
	l.detect.mu.Unlock()
	if err := l.Alert(StreamTarget, Alert{Rule: ruleOut, Severity: AlertWarning, Reason: "out", Identity: "ops/new"}); err != nil {
		t.Fatal(err)
	}
	l.detect.mu.Lock()
	defer l.detect.mu.Unlock()
	if n := len(l.detect.seen); n != maxAlertKeys {
		t.Errorf("%d identities tracked, want %d", n, maxAlertKeys)
	}
}

func TestCorrelationKeepsIdentitiesApart(t *testing.T) {
	corr := Correlation{Name: "c", Signals: []string{"scope.out", "body.large"}, Window: 5 * time.Minute, Severity: AlertHigh}
	l, sink, _ := openDetect(t, Options{Correlations: []Correlation{corr}})
	raise := func(r Rule, id, trust string) {
		t.Helper()
		a := Alert{Rule: r, Severity: AlertWarning, Reason: r.Name, Identity: id}
		if trust != "" {
			a.Attrs = map[string]any{"artex.attribution.identity_trust": trust}
		}
		if err := l.Alert(StreamTarget, a); err != nil {
			t.Fatal(err)
		}
	}
	raise(ruleOut, "ops/a", "verified")
	raise(ruleBody, "ops/b", "verified")
	raise(ruleOut, "", "")
	raise(ruleBody, "", "")
	raise(ruleOut, "ops/c", "claimed")
	raise(ruleOut, "ops/c", "verified")
	raise(ruleBody, "ops/c", "claimed")
	got := sink.alerts()
	if len(got) != 7 {
		t.Fatalf("%d alerts, want 7 (claimed and verified keys merged?)", len(got))
	}
	for i, r := range got[:6] {
		if r.Attrs["artex.alert.severity"] != "warning" {
			t.Errorf("alert %d raised: %v", i, r.Attrs)
		}
	}
	if got[6].Attrs["artex.alert.severity"] != "high" {
		t.Errorf("same identity and trust not correlated: %v", got[6].Attrs)
	}
	l.detect.mu.Lock()
	defer l.detect.mu.Unlock()
	if _, ok := l.detect.seen[""]; ok {
		t.Error("anonymous sightings tracked")
	}
}

func TestAlertAfterCloseFails(t *testing.T) {
	l, sink, _ := openDetect(t, Options{})
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := l.Alert(StreamAgent, Alert{Rule: ruleOut, Severity: AlertWarning, Reason: "late"}); !errors.Is(err, ErrClosed) {
		t.Errorf("alert after close: %v", err)
	}
	if n := len(sink.alerts()); n != 0 {
		t.Errorf("%d alerts written after close", n)
	}
}

func TestAlertRejectsUnknownSeverity(t *testing.T) {
	l, sink, _ := openDetect(t, Options{})
	for _, sev := range []AlertSeverity{"", "severe"} {
		if err := l.Alert(StreamAgent, Alert{Rule: ruleOut, Severity: sev, Reason: "x"}); err == nil {
			t.Errorf("severity %q accepted", sev)
		}
	}
	if n := len(sink.alerts()); n != 0 {
		t.Errorf("%d alerts written", n)
	}
}

func TestAlertOutOfOrderTimes(t *testing.T) {
	l, sink, _ := openDetect(t, Options{})
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{start.Add(10 * time.Minute), start} {
		if err := l.Alert(StreamAgent, Alert{Time: at, Rule: ruleOut, Severity: AlertWarning, Reason: "out"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(sink.alerts()); n != 1 {
		t.Fatalf("an earlier repeat was written: %d alerts", n)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	got := sink.alerts()
	if len(got) != 2 {
		t.Fatalf("%d alerts after close", len(got))
	}
	sum := got[1].Attrs
	if sum["artex.alert.count"] != int64(2) || sum["artex.alert.first_seen"] != start.Format(timeLayout) || sum["artex.alert.last_seen"] != start.Add(10*time.Minute).Format(timeLayout) {
		t.Errorf("summary %v", sum)
	}
}

func TestNoCorrelationsTracksNoSightings(t *testing.T) {
	l, _, _ := openDetect(t, Options{})
	if err := l.Alert(StreamTarget, Alert{Rule: ruleOut, Severity: AlertWarning, Reason: "out", Identity: "ops/a"}); err != nil {
		t.Fatal(err)
	}
	l.detect.mu.Lock()
	defer l.detect.mu.Unlock()
	if len(l.detect.seen) != 0 {
		t.Errorf("sightings tracked without correlations: %v", l.detect.seen)
	}
}
