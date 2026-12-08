package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/store"
	"github.com/SREsAreHumanToo/ARTEX-CC/traffic"
)

func TestScopeChange(t *testing.T) {
	for tool, want := range map[string]bool{
		"add_task_scope":    true,
		"add_company_scope": true,
		"approve_scope":     true,
		"switch_engagement": true,
		"import_engagement": true,
		"delete_engagement": true,
		"insert_assets":     false,
		"report_finding":    false,
	} {
		if scopeChange(tool) != want {
			t.Errorf("scopeChange(%q) = %v, want %v", tool, !want, want)
		}
	}
}

// Scope added while the proxy runs lets a blocked host through once the
// proxy hears of it: from this process, from another one through the change
// channel, or at the next periodic refresh.
func TestProxyScopeFollowsChanges(t *testing.T) {
	dsn := os.Getenv("ARTEX_TEST_PG")
	if dsn == "" {
		t.Skip("ARTEX_TEST_PG not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(target.Close)
	tr, err := traffic.Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go tr.Start()
	t.Cleanup(func() {
		_ = tr.Shutdown(context.Background())
		tr.Close()
	})
	tr.SetEgressPolicy(traffic.EgressBlock, nil)
	proxyURL, _ := url.Parse("http://" + tr.Addr())
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}}
	status := func() int {
		res, err := client.Get(target.URL)
		if err != nil {
			return 0
		}
		res.Body.Close()
		return res.StatusCode
	}
	eventually := func(what string, want int, nudge func()) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for status() != want {
			if time.Now().After(deadline) {
				t.Fatalf("%s: proxy never answered %d", what, want)
			}
			nudge()
			time.Sleep(50 * time.Millisecond)
		}
	}

	for _, via := range []string{"this process", "another process", "the periodic refresh"} {
		taskID, expID, err := s.CreateEngagement(ctx, "proxy-scope goal", "proxy-scope description")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddTaskScope(ctx, taskID, "root_domain", "proxy-scope.example", "", "manual"); err != nil {
			t.Fatal(err)
		}
		p := newProxyScope(tr.SetScope, s.LoadScope, func() int64 { return taskID })
		if err := p.refresh(ctx); err != nil {
			t.Fatal(err)
		}
		if got := status(); got != http.StatusForbidden {
			t.Fatalf("%s: out-of-scope GET = %d, want 403", via, got)
		}
		every := time.Hour
		if via == "the periodic refresh" {
			every = 100 * time.Millisecond
		}
		runCtx, stop := context.WithCancel(ctx)
		go p.run(runCtx, every)
		if via == "another process" {
			go store.ListenChanges(runCtx, dsn, "proxy-scope-test", func() int64 { return expID }, func(c store.Change) {
				if scopeChange(c.Tool) {
					p.changed()
				}
			})
		}

		if _, err := s.AddTaskScope(ctx, taskID, "ip", "127.0.0.1", "", "manual"); err != nil {
			t.Fatal(err)
		}
		nudge := func() {}
		switch via {
		case "this process":
			p.changed()
		case "another process":
			// Published until heard, since the listener may not be connected yet.
			nudge = func() {
				if err := s.PublishChange(ctx, store.NewChange("other", "add_task_scope", taskID, expID, nil)); err != nil {
					t.Fatal(err)
				}
			}
		}
		eventually(via, http.StatusOK, nudge)
		stop()
	}

	taskID, _, err := s.CreateEngagement(ctx, "proxy-scope goal", "proxy-scope description")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTaskScope(ctx, taskID, "ip", "127.0.0.1", "", "manual"); err != nil {
		t.Fatal(err)
	}
	p := newProxyScope(tr.SetScope, s.LoadScope, func() int64 { return taskID })
	if err := p.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	go p.run(ctx, time.Hour)
	eventually("before delete_engagement", http.StatusOK, func() {})
	if err := s.DeleteEngagement(ctx, taskID); err != nil {
		t.Fatal(err)
	}
	p.changed()
	eventually("after delete_engagement", http.StatusForbidden, func() {})
}

// The snapshot is stale from the moment the active engagement changes until
// the new engagement's scope is read, a failed read included, and open for
// an engagement with no host scope or none at all.
func TestProxyScopeEngagementSwitch(t *testing.T) {
	dsn := os.Getenv("ARTEX_TEST_PG")
	if dsn == "" {
		t.Skip("ARTEX_TEST_PG not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	scoped, _, err := s.CreateEngagement(ctx, "switch goal", "switch description")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTaskScope(ctx, scoped, "ip", "127.0.0.1", "", "manual"); err != nil {
		t.Fatal(err)
	}
	empty, _, err := s.CreateEngagement(ctx, "switch goal", "switch description")
	if err != nil {
		t.Fatal(err)
	}

	var fn traffic.ScopeFunc
	var active atomic.Int64
	failing := false
	load := func(ctx context.Context, id int64) (*store.Scope, error) {
		if failing {
			return nil, errors.New("database unavailable")
		}
		return s.LoadScope(ctx, id)
	}
	p := newProxyScope(func(f traffic.ScopeFunc) { fn = f }, load, active.Load)
	check := func(what string, want traffic.ScopeCheck) {
		t.Helper()
		got := fn("127.0.0.1")
		got.Rule = ""
		if got != want {
			t.Errorf("%s: 127.0.0.1 = %+v, want %+v", what, got, want)
		}
	}
	refresh := func() {
		t.Helper()
		if err := p.refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}

	active.Store(scoped)
	refresh()
	check("scoped engagement", traffic.ScopeCheck{InScope: true})
	active.Store(empty)
	check("switched, not read yet", traffic.ScopeCheck{Stale: true})
	failing = true
	if err := p.refresh(ctx); err == nil {
		t.Fatal("refresh did not fail")
	}
	check("switched, read failed", traffic.ScopeCheck{Stale: true})
	failing = false
	refresh()
	check("engagement with no host scope", traffic.ScopeCheck{InScope: true, Open: true})
	active.Store(0)
	check("switched to none, not read yet", traffic.ScopeCheck{Stale: true})
	refresh()
	check("no engagement", traffic.ScopeCheck{InScope: true, Open: true})
}
