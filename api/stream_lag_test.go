package api

import (
	"bufio"
	"context"
	"encoding/json"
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
