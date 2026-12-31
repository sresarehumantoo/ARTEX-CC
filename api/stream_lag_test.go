package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/internal/httpserver"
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
	t.Cleanup(srv.Close)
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
	t.Cleanup(srv.Close)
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

// internal/httpserver gives each piece of a response its own write deadline, so
// a client that keeps reading slowly is not cut off by one.
func TestStreamsEndForASlowReader(t *testing.T) {
	_, a := newChatTestServer(t, nil)
	c, err := a.chat.Create(CreateConversationRequest{})
	if err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("x", 60<<10)
	for range 200 {
		emitChatEvent(a.chat, a.hub, c.ID, ChatEvent{Kind: ChatKindText, Text: pad})
		a.logs.add(LogEntry{Level: "info", Message: "line", Attrs: map[string]any{"pad": pad}})
	}
	for _, path := range []string{"/api/conversations/" + c.ID + "/stream?last_event_id=0", "/api/logs/stream?after=0"} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{})
		mux := http.NewServeMux()
		a.registerChatRoutes(mux)
		mux.HandleFunc("GET /api/logs/stream", a.handleLogStream)
		srv := httpserver.New("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(ended)
			mux.ServeHTTP(w, r)
		}))
		go func() { _ = srv.Serve(ln) }()
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		// Small, so that the server's writes go on at the pace of the reads.
		_ = conn.(*net.TCPConn).SetReadBuffer(32 << 10)
		fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: localhost\r\n\r\n", path)
		go func() {
			for buf := make([]byte, 15<<10); ; time.Sleep(50 * time.Millisecond) {
				if _, err := io.ReadFull(conn, buf); err != nil {
					return
				}
			}
		}()
		time.Sleep(2500 * time.Millisecond)
		a.EndStreams()
		select {
		case <-ended:
		case <-time.After(3 * time.Second):
			t.Errorf("%s still open 3 seconds after EndStreams", path)
		}
		srv.Close()
		conn.Close()
		a.streams, a.endStreams = context.WithCancel(context.Background())
	}
}
