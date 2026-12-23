package oob

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClientRegistersMintsAndPolls(t *testing.T) {
	ctx := context.Background()
	srv := newFakeServer(t, "s3cret")
	c, err := New(ctx, Config{ServerURL: srv.URL + "/", Domain: "OOB.Example.Test.", Token: "s3cret"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c.Domain() != "oob.example.test" {
		t.Errorf("Domain = %q", c.Domain())
	}
	if !srv.registered(c.correlationID) {
		t.Fatal("the client did not register its correlation id")
	}

	sub, err := c.NewSubdomain()
	if err != nil {
		t.Fatal(err)
	}
	other, _ := c.NewSubdomain()
	if len(sub) != SubdomainLength || !strings.HasPrefix(sub, c.correlationID) || sub == other {
		t.Errorf("subdomains %q, %q: want %d characters under %q, distinct", sub, other, SubdomainLength, c.correlationID)
	}
	if strings.Trim(sub[correlationIDLength:], nonceAlphabet) != "" {
		t.Errorf("nonce %q has characters outside [a-z0-9]", sub[correlationIDLength:])
	}

	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	srv.push(t, c.correlationID, wireInteraction{Protocol: "dns", UniqueID: sub, FullID: "data." + sub, QType: "TXT", RemoteAddress: "203.0.113.4", Timestamp: at})
	srv.push(t, c.correlationID, wireInteraction{
		Protocol: "http", UniqueID: sub, FullID: sub, RemoteAddress: "198.51.100.2:51234", Timestamp: at,
		RawRequest: "GET /x?y=1 HTTP/1.1\r\nHost: " + sub + ".oob.example.test\r\nUser-Agent: curl\r\n\r\n",
	})

	got, err := c.Poll(ctx)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Poll returned %d callbacks, want 2: %+v", len(got), got)
	}
	if got[0].Protocol != "dns" || got[0].QueryName != "data."+sub+".oob.example.test" || got[0].DNSQType != "TXT" || !got[0].ReceivedAt.Equal(at) {
		t.Errorf("dns callback = %+v", got[0])
	}
	if got[1].HTTPMethod != "GET" || got[1].HTTPPath != "/x?y=1" || got[1].SourceIP != "198.51.100.2" || len(got[1].Headers) != 2 {
		t.Errorf("http callback = %+v", got[1])
	}
	if again, err := c.Poll(ctx); err != nil || len(again) != 0 {
		t.Errorf("second poll = %+v, %v; the server drops what it handed out", again, err)
	}
}

func TestClientRefusedToken(t *testing.T) {
	srv := newFakeServer(t, "right")
	_, err := New(context.Background(), Config{ServerURL: srv.URL, Token: "wrong"})
	if err == nil || !strings.Contains(err.Error(), "ARTEX_OOB_TOKEN") {
		t.Errorf("New with a wrong token: err = %v", err)
	}
}

func TestClientServerURL(t *testing.T) {
	srv := newFakeServer(t, "")
	for _, bad := range []string{"", "ftp://oob.example.test", "https://", "oob.example.test"} {
		if _, err := New(context.Background(), Config{ServerURL: bad}); err == nil {
			t.Errorf("New(%q) accepted", bad)
		}
	}
	c, err := New(context.Background(), Config{ServerURL: srv.URL + "/?ignored=1#frag"})
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimPrefix(srv.URL, "http://"); !strings.HasPrefix(want, c.Domain()) {
		t.Errorf("Domain = %q, want the server's host from %q", c.Domain(), srv.URL)
	}
}

func TestPollErrors(t *testing.T) {
	ctx := context.Background()
	srv := newFakeServer(t, "")
	c, err := New(ctx, Config{ServerURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	sub, _ := c.NewSubdomain()
	srv.pushRaw(c.correlationID, "not base64!")
	srv.pushRaw(c.correlationID, sealItem(t, []byte("not json")))
	srv.push(t, c.correlationID, wireInteraction{Protocol: "dns", UniqueID: sub})
	got, err := c.Poll(ctx)
	if err != nil || len(got) != 1 || got[0].UniqueID != sub {
		t.Errorf("Poll with two broken items = %+v, %v; want only the good one", got, err)
	}

	srv.forget()
	if _, err := c.Poll(ctx); !errors.Is(err, ErrNotRegistered) {
		t.Fatalf("Poll after the server forgot the client: err = %v, want ErrNotRegistered", err)
	}
	if err := c.Reregister(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Poll(ctx); err != nil {
		t.Errorf("Poll after registering again: %v", err)
	}

	srv.Close()
	_, err = c.Poll(ctx)
	if err == nil || strings.Contains(err.Error(), c.secret) {
		t.Errorf("Poll of a closed server: err = %v; want an error without the secret key", err)
	}
}

func TestSessionResumesAcrossRuns(t *testing.T) {
	ctx := context.Background()
	srv := newFakeServer(t, "")
	srv.refuseExisting = true
	path := filepath.Join(t.TempDir(), "oob", "session.json")

	first, err := New(ctx, Config{ServerURL: srv.URL, SessionPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("session file: %v, %v; want mode 0600", fi, err)
		}
	}
	if err := first.Close(ctx); err != nil || !srv.registered(first.correlationID) {
		t.Fatalf("Close of a kept session: %v; it must stay registered", err)
	}

	// The server still holds the registration and refuses it again; the
	// resumed client still polls under it.
	second, err := New(ctx, Config{ServerURL: srv.URL, SessionPath: path})
	if err != nil {
		t.Fatalf("resuming: %v", err)
	}
	if second.correlationID != first.correlationID || second.secret != first.secret {
		t.Fatal("the second run did not resume the first run's session")
	}
	sub, _ := first.NewSubdomain()
	srv.push(t, first.correlationID, wireInteraction{Protocol: "dns", UniqueID: sub})
	if got, err := second.Poll(ctx); err != nil || len(got) != 1 {
		t.Errorf("the resumed client polled %+v, %v", got, err)
	}

	other := newFakeServer(t, "")
	third, err := New(ctx, Config{ServerURL: other.URL, SessionPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if third.correlationID == first.correlationID {
		t.Error("a session made for another server was reused")
	}
	var saved session
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &saved); err != nil || saved.ServerURL != other.URL {
		t.Errorf("session file now = %+v, %v; want the new server's", saved, err)
	}
}

func TestConcurrentStartsShareOneSession(t *testing.T) {
	srv := newFakeServer(t, "")
	path := filepath.Join(t.TempDir(), "session.json")
	ids := make([]string, 4)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			c, err := New(context.Background(), Config{ServerURL: srv.URL, SessionPath: path})
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = c.correlationID
		})
	}
	wg.Wait()
	for _, id := range ids[1:] {
		if id != ids[0] {
			t.Fatalf("concurrent starts used different sessions: %v", ids)
		}
	}
}

func TestCloseDeregistersInMemorySession(t *testing.T) {
	ctx := context.Background()
	srv := newFakeServer(t, "")
	c, err := New(ctx, Config{ServerURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if srv.registered(c.correlationID) {
		t.Error("Close left an in-memory session registered")
	}
}

func TestCorruptSessionFile(t *testing.T) {
	srv := newFakeServer(t, "")
	path := filepath.Join(t.TempDir(), "session.json")
	bad := `{"server_url":"` + srv.URL + `","correlation_id":"short","secret_key":"x","private_key":"nope"}`
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(context.Background(), Config{ServerURL: srv.URL, SessionPath: path}); err == nil {
		t.Error("a session with no usable key was accepted")
	}
}

func TestIsPublicServer(t *testing.T) {
	for host, want := range map[string]bool{
		"oast.pro": true, "abc.OAST.FUN.": true, "interact.sh": true,
		"oob.example.com": false, "notoast.pro": false, "oast.pro.example.com": false, "": false,
	} {
		if got := IsPublicServer(host); got != want {
			t.Errorf("IsPublicServer(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestCorrelationIDsAreXIDs(t *testing.T) {
	for range 200 {
		id, err := newCorrelationID()
		if err != nil {
			t.Fatal(err)
		}
		if !validCorrelationID(id) {
			t.Fatalf("newCorrelationID() = %q, not a valid xid", id)
		}
	}
	// An xid's last character carries one data bit; the other four must be
	// zero, so "1" ends no xid while "0" may.
	for id, want := range map[string]bool{
		"00000000000000000000": true, "0000000000000000000g": true, "00000000000000000001": false,
		"0000000000000000000w": false, "0000000000000000000": false, "000000000000000000000": false,
	} {
		if got := validCorrelationID(id); got != want {
			t.Errorf("validCorrelationID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestResumedSessionStillChecksTheToken(t *testing.T) {
	ctx := context.Background()
	srv := newFakeServer(t, "right")
	path := filepath.Join(t.TempDir(), "session.json")
	if _, err := New(ctx, Config{ServerURL: srv.URL, Token: "right", SessionPath: path}); err != nil {
		t.Fatal(err)
	}
	_, err := New(ctx, Config{ServerURL: srv.URL, Token: "wrong", SessionPath: path})
	if err == nil || !strings.Contains(err.Error(), "ARTEX_OOB_TOKEN") {
		t.Errorf("resuming with a wrong token: err = %v", err)
	}
}

func TestPollFailures(t *testing.T) {
	ctx := context.Background()
	srv := newFakeServer(t, "")
	c, err := New(ctx, Config{ServerURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := c.NewSubdomain()

	srv.pollStatus = http.StatusBadGateway
	_, err = c.Poll(ctx)
	var serr *statusError
	if !errors.As(err, &serr) || serr.status != http.StatusBadGateway {
		t.Errorf("Poll on a 502: err = %v", err)
	}
	if err != nil && strings.Contains(err.Error(), c.secret) {
		t.Errorf("the error carries the secret key the reply echoed: %v", err)
	}
	srv.pollStatus = 0

	srv.badKey = true
	srv.push(t, c.correlationID, wireInteraction{Protocol: "dns", UniqueID: sub})
	if _, err := c.Poll(ctx); err == nil || !strings.Contains(err.Error(), "aes_key") {
		t.Errorf("Poll with a wrongly sealed key: err = %v", err)
	}
	srv.badKey = false

	old := maxPollResponse
	maxPollResponse = 4096
	t.Cleanup(func() { maxPollResponse = old })
	srv.pad = 8192
	srv.push(t, c.correlationID, wireInteraction{Protocol: "dns", UniqueID: sub})
	if _, err := c.Poll(ctx); err == nil {
		t.Error("Poll of a reply past the overall limit returned no error")
	}
	srv.pad = 100
	srv.push(t, c.correlationID, wireInteraction{Protocol: "dns", UniqueID: sub})
	if got, err := c.Poll(ctx); err != nil || len(got) != 1 {
		t.Errorf("Poll of a reply with tld_data = %+v, %v; want it ignored", got, err)
	}
}

func TestDecodePollSkipsOversizedItems(t *testing.T) {
	old := maxPollItem
	maxPollItem = 8
	t.Cleanup(func() { maxPollItem = old })
	// aes_key comes after data, as interactsh sends it; the middle item is
	// over the per-item limit and is skipped, the rest kept.
	body := `{"data":["ab","superlongitemthatexceeds","cd"],"aes_key":"KEY"}`
	data, key, skipped, err := decodePoll(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "KEY" {
		t.Errorf("aes_key = %q, want KEY", key)
	}
	if skipped != 1 || !slices.Equal(data, []string{"ab", "cd"}) {
		t.Errorf("data = %v, skipped = %d; want [ab cd] and 1 skipped", data, skipped)
	}
}

func TestBadServerURLHidesPassword(t *testing.T) {
	for _, raw := range []string{"https://user:hunter2@[::1", "ftp://user:hunter2@oob.example.test"} {
		_, err := New(context.Background(), Config{ServerURL: raw})
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("New(%q): err = %v; want an error without the password", raw, err)
		}
	}
}

func TestUnreadableSessionFileNamesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := New(context.Background(), Config{ServerURL: newFakeServer(t, "").URL, SessionPath: path})
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("err = %v; want one naming %s", err, path)
	}
}
