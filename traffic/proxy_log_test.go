package traffic

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/sirupsen/logrus"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureProxyJSON(t *testing.T) *syncBuffer {
	t.Helper()
	std := logrus.StandardLogger()
	formatter, out := std.Formatter, std.Out
	t.Cleanup(func() {
		logrus.SetFormatter(formatter)
		logrus.SetOutput(out)
	})
	buf := &syncBuffer{}
	LogProxyJSON(buf, nil)
	return buf
}

func TestProxyLogJSON(t *testing.T) {
	var buf bytes.Buffer
	log := logrus.New()
	log.SetFormatter(proxyLogJSON{[]slog.Attr{slog.String("service.name", "artex-cc")}})
	log.SetOutput(&buf)
	u, _ := url.Parse("https://bob:hunter2@h.test/reset?token=s3cret")
	log.WithFields(logrus.Fields{"url": u, "err": &url.Error{Op: "Get", URL: u.String(), Err: io.EOF}}).
		Errorf("Get %q: EOF\ngoroutine 1", u)
	log.Warn("WSS://h.test/?k=s3cret")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2: %q", len(lines), lines)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["level"] != "ERROR" || rec["service.name"] != "artex-cc" || rec["time"] == nil {
		t.Errorf("record = %v", rec)
	}
	const want = "https://h.test/reset?token=REDACTED"
	if rec["url"] != want || rec["msg"] != `Get "`+want+"\": EOF\ngoroutine 1" || rec["err"] != `Get "`+want+`": EOF` {
		t.Errorf("record = %v", rec)
	}
	for _, secret := range []string{"hunter2", "bob", "s3cret"} {
		if strings.Contains(buf.String(), secret) {
			t.Errorf("log carries %q: %s", secret, buf.String())
		}
	}
}

// go-mitmproxy logs the URL of a request whose upstream fails in an unusual
// way.
func TestProxyLogJSONOfFailedRequest(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = http.ReadRequest(bufio.NewReader(c))
			_, _ = io.WriteString(c, "not http\r\n\r\n")
			c.Close()
		}
	}()
	buf := captureProxyJSON(t)
	res, err := proxyClient(t, startProxy(t)).Get("http://" + ln.Addr().String() + "/reset?token=s3cret")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	out := buf.String()
	if !strings.Contains(out, "/reset?token=REDACTED") {
		t.Errorf("the failed request was not logged: %s", out)
	}
	if strings.Contains(out, "s3cret") {
		t.Errorf("log carries the token: %s", out)
	}
	for line := range strings.Lines(out) {
		if !json.Valid([]byte(line)) {
			t.Errorf("not JSON: %s", line)
		}
	}
}
