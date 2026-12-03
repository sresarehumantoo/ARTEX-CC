package traffic

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A streamed response through the proxy reaches the client complete whether
// the client keeps the connection alive, as Node's fetch does, or sends
// Connection: close, over plain HTTP and through the MITM TLS tunnel to an
// HTTP/1.1 or HTTP/2 upstream, for target and Anthropic hosts alike.
func TestSSEThroughProxyCompletes(t *testing.T) {
	type upstream struct {
		name      string
		tls, h2   bool
		anthropic bool
	}
	for _, up := range []upstream{
		{name: "http"},
		{name: "https", tls: true},
		{name: "https-h2", tls: true, h2: true},
		{name: "anthropic", tls: true, anthropic: true},
		{name: "anthropic-h2", tls: true, h2: true, anthropic: true},
	} {
		for _, keepAlive := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/keepalive=%v", up.name, keepAlive), func(t *testing.T) {
				srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					fl := w.(http.Flusher)
					for i := range 5 {
						fmt.Fprintf(w, "event: content_block_delta\ndata: {\"index\":%d}\n\n", i)
						fl.Flush()
						time.Sleep(5 * time.Millisecond)
					}
					fmt.Fprint(w, "event: message_stop\ndata: {}\n\n")
				}))
				srv.EnableHTTP2 = up.h2
				if up.tls {
					srv.StartTLS()
				} else {
					srv.Start()
				}
				t.Cleanup(srv.Close)
				var tr *Traffic
				if up.anthropic {
					u, _ := url.Parse(srv.URL)
					a, _, log := anthropicSetup(t, u.Host, false)
					t.Cleanup(func() { closeAudit(t, a, log) })
					tr = a
				} else {
					tr = startProxy(t)
				}
				client := proxyClient(t, tr)
				client.Transport.(*http.Transport).DisableKeepAlives = !keepAlive
				for round := range 2 {
					res, err := client.Do(anthropicRequest(t, srv.URL, true))
					if err != nil {
						t.Fatal(err)
					}
					body, err := io.ReadAll(res.Body)
					res.Body.Close()
					if err != nil {
						t.Fatalf("round %d: %v after %q", round, err, body)
					}
					if strings.Count(string(body), "content_block_delta") != 5 || !strings.HasSuffix(string(body), "event: message_stop\ndata: {}\n\n") {
						t.Fatalf("round %d: incomplete stream %q", round, body)
					}
				}
			})
		}
	}
}
