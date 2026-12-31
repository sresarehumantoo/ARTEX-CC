package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// openStream returns the stream at url once the server has begun it.
func openStream(t *testing.T, url string) *bufio.Reader {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	r := bufio.NewReader(resp.Body)
	if line, err := r.ReadString('\n'); err != nil || line != ": connected\n" {
		t.Fatalf("first line %q, %v", line, err)
	}
	return r
}

// nextData returns the next event's data.
func nextData(t *testing.T, r *bufio.Reader) []byte {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("stream ended: %v", err)
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			return []byte(data)
		}
	}
}

func TestChatStreamSendsEverythingToASlowClient(t *testing.T) {
	srv, a := newChatTestServer(t, nil)
	c := createConv(t, srv.URL)
	emit := func(n int) {
		for range n {
			emitChatEvent(a.chat, a.hub, c.ID, ChatEvent{Kind: ChatKindText, Text: strings.Repeat("x", 60<<10)})
		}
	}
	emit(3)
	live := openStream(t, srv.URL+"/api/conversations/"+c.ID+"/stream")
	resumed := openStream(t, srv.URL+"/api/conversations/"+c.ID+"/stream?last_event_id=1")
	emit(400)
	for name, s := range map[string]struct {
		r     *bufio.Reader
		first int64
	}{"live": {live, 4}, "resumed": {resumed, 2}} {
		for want := s.first; want <= 403; want++ {
			var ev ChatEvent
			if err := json.Unmarshal(nextData(t, s.r), &ev); err != nil {
				t.Fatal(err)
			}
			if ev.Seq != want || len(ev.Text) != 60<<10 {
				t.Fatalf("%s: got event %d with %d bytes, want %d", name, ev.Seq, len(ev.Text), want)
			}
		}
	}
	emit(1)
	var ev ChatEvent
	if err := json.Unmarshal(nextData(t, live), &ev); err != nil || ev.Seq != 404 {
		t.Fatalf("after catching up: %d, %v", ev.Seq, err)
	}
}

func TestLogStreamSendsEverythingToASlowClient(t *testing.T) {
	a := newTestAPI(&mockStore{})
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	a.logs.add(LogEntry{Level: "info", Message: "before"})
	r := openStream(t, srv.URL+"/api/logs/stream?level=warn")
	const lines = logBufferSize - 100
	for i := range lines {
		level := "warn"
		if i%3 == 0 {
			level = "info"
		}
		a.logs.add(LogEntry{Level: level, Message: "line", Attrs: map[string]any{"i": i, "pad": strings.Repeat("x", 16<<10)}})
	}
	for i := range lines {
		if i%3 == 0 {
			continue
		}
		var e LogEntry
		if err := json.Unmarshal(nextData(t, r), &e); err != nil {
			t.Fatal(err)
		}
		if e.Attrs["i"] != float64(i) {
			t.Fatalf("got line %v, want %d", e.Attrs["i"], i)
		}
	}
}

func TestLogStreamAfterARestart(t *testing.T) {
	before := NewLogBuffer(NewHub())
	for range 50 {
		before.add(LogEntry{Level: "info", Message: "old"})
	}
	last := before.Entries(0, "")[49].Seq
	time.Sleep(100 * time.Millisecond)
	after := NewLogBuffer(NewHub())
	after.add(LogEntry{Level: "info", Message: "new"})
	if got := after.Entries(last, ""); len(got) != 1 {
		t.Errorf("a client that saw line %d gets %d lines of the new process, want 1", last, len(got))
	}
}

func TestEventStreamEndsForAClientThatFallsBehind(t *testing.T) {
	a := newTestAPI(&mockStore{})
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	r := openStream(t, srv.URL+"/api/events")
	const sent = 400
	for i := range sent {
		a.Broadcast("test", map[string]any{"i": i, "pad": strings.Repeat("x", 60<<10)})
	}
	for want := 0; ; want++ {
		line, err := r.ReadString('\n')
		for err == nil && !strings.HasPrefix(line, "data: ") {
			line, err = r.ReadString('\n')
		}
		if errors.Is(err, io.EOF) {
			if want == 0 || want == sent {
				t.Fatalf("ended after %d events", want)
			}
			return
		}
		var ev struct{ Data struct{ I int } }
		if err := errors.Join(err, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev)); err != nil {
			t.Fatalf("after %d events: %v", want, err)
		}
		if ev.Data.I != want {
			t.Fatalf("got event %d, want %d", ev.Data.I, want)
		}
	}
}
