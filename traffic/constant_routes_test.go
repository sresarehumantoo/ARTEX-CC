package traffic

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
)

func seedRoute(t *testing.T, tr *Traffic, prefix, host, method, tmpl string, n int, url func(int) string, reqBody func(int) []byte, status int, respHead func(int) string, respBody func(int) []byte) {
	t.Helper()
	for i := range n {
		var rb []byte
		if reqBody != nil {
			rb = reqBody(i)
		}
		body := respBody(i)
		seedExchangeAt(t, tr, fmt.Sprintf("%s-%02d", prefix, i), host, method, tmpl, url(i), status, "text/html",
			len(rb), len(body), "", rb, respHead(i), body, int64(1000+i))
	}
}

func same(s string) func(int) []byte  { return func(int) []byte { return []byte(s) } }
func fixed(s string) func(int) string { return func(int) string { return s } }

func TestPatternsConstantRoutes(t *testing.T) {
	t.Parallel()
	tr := openTestTraffic(t)
	waf := "<html>Request blocked</html>"
	seedRoute(t, tr, "waf", "app.test", "GET", "/search", 6,
		func(i int) string { return fmt.Sprintf("https://app.test/search?q=%d", i) }, nil,
		403, fixed("HTTP 403\nContent-Type: text/html\n"), same(waf))
	seedRoute(t, tr, "login", "app.test", "POST", "/login", 5,
		fixed("https://app.test/login"), func(i int) []byte { return fmt.Appendf(nil, "user=admin&pass=p%d", i) },
		200, fixed("HTTP 200\n"), same(`{"ok":false}`))
	seedRoute(t, tr, "vary", "app.test", "GET", "/item", 6,
		func(i int) string { return fmt.Sprintf("https://app.test/item?id=%d", i) }, nil,
		200, fixed("HTTP 200\n"), func(i int) []byte { return fmt.Appendf(nil, "item-%d", i) })
	seedRoute(t, tr, "few", "app.test", "GET", "/few", 4,
		func(i int) string { return fmt.Sprintf("https://app.test/few?x=%d", i) }, nil,
		200, fixed("HTTP 200\n"), same("same"))
	seedRoute(t, tr, "poll", "app.test", "GET", "/status", 10,
		fixed("https://app.test/status"), nil,
		200, fixed("HTTP 200\n"), same("up"))
	seedRoute(t, tr, "asset", "app.test", "GET", "/app.js", 6,
		func(i int) string { return fmt.Sprintf("https://app.test/app.js?v=%d", i) }, nil,
		200, fixed("HTTP 200\n"), same("console.log(1)"))
	seedRoute(t, tr, "redir", "app.test", "GET", "/go", 6,
		func(i int) string { return fmt.Sprintf("https://app.test/go?to=/p%d", i) }, nil,
		302, func(i int) string { return fmt.Sprintf("HTTP 302\nLocation: /p%d\n", i) }, same(""))
	seedRoute(t, tr, "status", "app.test", "GET", "/mixed", 6,
		func(i int) string { return fmt.Sprintf("https://app.test/mixed?q=%d", i) }, nil,
		200, fixed("HTTP 200\n"), same("x"))
	if _, err := tr.DB().Exec(`UPDATE exchanges SET status = 500 WHERE id = 'status-03'`); err != nil {
		t.Fatal(err)
	}

	p, err := tr.Patterns("")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ConstantRoute{}
	for _, c := range p.ConstantRoutes {
		got[c.Method+" "+c.Path] = c
	}
	if len(got) != 2 {
		t.Fatalf("constant routes = %+v, want GET /search and POST /login", p.ConstantRoutes)
	}
	sum := sha256.Sum256([]byte(waf))
	want := ConstantRoute{Host: "app.test", Method: "GET", Path: "/search", Inputs: 6, Requests: 6, Status: 403,
		RespLen: len(waf), BodySHA256: hex.EncodeToString(sum[:]), SampleID: "waf-05"}
	if got["GET /search"] != want {
		t.Errorf("GET /search = %+v, want %+v", got["GET /search"], want)
	}
	if c := got["POST /login"]; c.Inputs != 5 {
		t.Errorf("POST /login distinct inputs = %d, want 5", c.Inputs)
	}
	if p.ConstantRoutes[0].Path != "/search" {
		t.Errorf("first constant route = %q, want /search (most inputs)", p.ConstantRoutes[0].Path)
	}

	p, err = tr.Patterns("other.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.ConstantRoutes) != 0 {
		t.Errorf("host filter: constant routes = %+v, want none", p.ConstantRoutes)
	}
}

func TestPatternsConstantRouteSameRedirect(t *testing.T) {
	t.Parallel()
	tr := openTestTraffic(t)
	seedRoute(t, tr, "auth", "app.test", "GET", "/admin/{id}", 5,
		func(i int) string { return fmt.Sprintf("https://app.test/admin/%d", i) }, nil,
		302, fixed("HTTP 302\nLocation: /login\n"), same(""))
	p, err := tr.Patterns("app")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.ConstantRoutes) != 1 || p.ConstantRoutes[0].Location != "/login" || p.ConstantRoutes[0].Inputs != 5 {
		t.Fatalf("constant routes = %+v, want /admin/{id} redirecting to /login", p.ConstantRoutes)
	}
}
