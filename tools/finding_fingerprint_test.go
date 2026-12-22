package tools

import "testing"

type fpReport struct {
	vulnclass string
	assets    []int64
	loc       FindingLocation
}

func (r fpReport) key() string { return FindingFingerprint(r.vulnclass, r.assets, r.loc) }

func get(path, param string) FindingLocation {
	return FindingLocation{Method: "GET", Path: path, Parameter: param}
}

func TestFindingFingerprintSameFinding(t *testing.T) {
	t.Parallel()
	a5 := []int64{5}
	cases := []struct {
		name string
		a, b fpReport
	}{
		{"xss with payload url and case",
			fpReport{"Reflected XSS", a5, FindingLocation{Method: "get", Path: "https://shop.test/search?q=<script>alert(1)</script>", Parameter: "q"}},
			fpReport{"reflected-xss", a5, FindingLocation{Method: "GET ", Path: "/search", Parameter: " Q"}}},
		{"sqli with different payloads",
			fpReport{"SQL Injection", a5, get("/products?id=1'+OR+1=1--", "id")},
			fpReport{"sqli", a5, get("http://shop.test/products?id=2%20AND%20SLEEP(5)", "id")}},
		{"idor on different object ids",
			fpReport{"IDOR", a5, get("/api/users/12", "")},
			fpReport{"Insecure Direct Object Reference (IDOR)", a5, get("/api/users/7/", "")}},
		{"idor with placeholder spellings",
			fpReport{"BOLA", a5, get("/api/users/{userId}/orders/:orderId", "")},
			fpReport{"idor", a5, get("/api/users/42/orders/<id>", "")}},
		{"uuid and hex segments",
			fpReport{"idor", a5, get("/orders/3f2b8c1e-9a4d-4c7e-8f00-1a2b3c4d5e6f", "")},
			fpReport{"idor", a5, get("/orders/507f1f77bcf86cd799439011", "")}},
		{"lfi reading different files",
			fpReport{"Local File Inclusion", a5, get("/download?file=../../etc/passwd", "file")},
			fpReport{"LFI", a5, get("/download?file=....//....//etc/shadow", "file")}},
		{"graphql operation case",
			fpReport{"idor", a5, FindingLocation{Method: "POST", Path: "/graphql", Operation: "User", Parameter: "id"}},
			fpReport{"IDOR", a5, FindingLocation{Method: "post", Path: "/GraphQL", Operation: "user", Parameter: "ID"}}},
		{"asset order and repeats",
			fpReport{"xss", []int64{9, 5}, get("/search", "q")},
			fpReport{"xss", []int64{5, 9, 5}, get("/search", "q")}},
		{"long form with its acronym in parentheses",
			fpReport{"Insecure Direct Object Reference (IDOR)", a5, get("/api/users/12", "")},
			fpReport{"IDOR", a5, get("/api/users/7", "")}},
		{"acronym with its long form in parentheses",
			fpReport{"SQLi (SQL Injection)", a5, get("/products", "id")},
			fpReport{"sql injection", a5, get("/products", "id")}},
		{"same qualifier in other spellings",
			fpReport{"Cross-Site Scripting (Reflected)", a5, get("/search", "q")},
			fpReport{"XSS (reflected)", a5, get("/search", "q")}},
		{"digit-bearing token segment",
			fpReport{"idor", a5, get("/files/a1b2c3d4e5f6g7h8i9j0k1l2m3", "")},
			fpReport{"idor", a5, get("/files/{token}", "")}},
		{"repeated leading slashes",
			fpReport{"xss", a5, get("//search", "q")},
			fpReport{"xss", a5, get("/search", "q")}},
		{"url and path with an encoded segment",
			fpReport{"xss", a5, get("https://shop.test/user%20search", "q")},
			fpReport{"xss", a5, get("/user%20search", "q")}},
		{"qualifier that only cites a cwe",
			fpReport{"XSS (CWE-79)", a5, get("/search", "q")},
			fpReport{"xss", a5, get("/search", "q")}},
		{"qualifier that only gives a severity",
			fpReport{"Reflected XSS (High)", a5, get("/search", "q")},
			fpReport{"reflected xss", a5, get("/search", "q")}},
		{"qualifier that only cites an owasp code",
			fpReport{"SQL Injection (OWASP A03:2021)", a5, get("/products", "id")},
			fpReport{"sqli (A3)", a5, get("/products", "id")}},
		{"header parameter case",
			fpReport{"CORS origin reflection", a5, get("/api/account", "Origin")},
			fpReport{"cors origin reflection", a5, get("/api/account/", "origin")}},
	}
	for _, c := range cases {
		ka, kb := c.a.key(), c.b.key()
		if ka == "" || ka != kb {
			t.Errorf("%s: keys %q and %q, want one key", c.name, ka, kb)
		}
	}
}

func TestFindingFingerprintDifferentFindings(t *testing.T) {
	t.Parallel()
	a5 := []int64{5}
	post := func(path, op, param string) FindingLocation {
		return FindingLocation{Method: "POST", Path: path, Operation: op, Parameter: param}
	}
	cases := []struct {
		name string
		a, b fpReport
	}{
		{"two injectable parameters in one url",
			fpReport{"Reflected XSS", a5, get("/search?q=x&lang=en", "q")},
			fpReport{"Reflected XSS", a5, get("/search?q=x&lang=en", "lang")}},
		{"sqlmap -p cat and -p id on one url",
			fpReport{"sqli", a5, get("/listproducts.php?cat=1&id=2", "cat")},
			fpReport{"sqli", a5, get("/listproducts.php?cat=1&id=2", "id")}},
		{"graphql user and order queries",
			fpReport{"idor", a5, post("/graphql", "user", "id")},
			fpReport{"idor", a5, post("/graphql", "order", "id")}},
		{"json-rpc methods",
			fpReport{"broken access control", a5, post("/rpc", "user.get", "")},
			fpReport{"broken access control", a5, post("/rpc", "user.delete", "")}},
		{"jwt alg none and cracked secret on one header",
			fpReport{"JWT none algorithm accepted", a5, get("/api/me", "Authorization")},
			fpReport{"JWT weak HMAC secret", a5, get("/api/me", "Authorization")}},
		{"cors reflected and null origin",
			fpReport{"CORS arbitrary origin reflection", a5, get("/api/account", "Origin")},
			fpReport{"CORS null origin allowed", a5, get("/api/account", "Origin")}},
		{"cookie without httponly and without secure",
			fpReport{"Cookie without HttpOnly", a5, FindingLocation{Method: "POST", Path: "/login", Parameter: "session"}},
			fpReport{"Cookie without Secure flag", a5, FindingLocation{Method: "POST", Path: "/login", Parameter: "session"}}},
		{"session fixation through url and through cookie",
			fpReport{"session fixation", a5, FindingLocation{Method: "POST", Path: "/login", Parameter: "jsessionid"}},
			fpReport{"session fixation", a5, FindingLocation{Method: "POST", Path: "/login", Parameter: "session"}}},
		{"reflected and stored xss in one parameter",
			fpReport{"Reflected XSS", a5, get("/search", "q")},
			fpReport{"Stored XSS", a5, get("/search", "q")}},
		{"reflected and dom xss in one parameter",
			fpReport{"Reflected XSS", a5, get("/search", "q")},
			fpReport{"DOM-based XSS", a5, get("/search", "q")}},
		{"error-based and second-order sqli in one parameter",
			fpReport{"SQL injection (error-based)", a5, get("/profile", "id")},
			fpReport{"Second-order SQL injection", a5, get("/profile", "id")}},
		{"information disclosures on one endpoint",
			fpReport{"Stack trace disclosure", a5, get("/api/orders", "")},
			fpReport{"Internal IP disclosure", a5, get("/api/orders", "X-Backend-Server")}},
		{"same path on two methods",
			fpReport{"idor", a5, get("/api/users/{id}", "")},
			fpReport{"idor", a5, FindingLocation{Method: "DELETE", Path: "/api/users/{id}"}}},
		{"same endpoint on two assets",
			fpReport{"xss", a5, get("/search", "q")},
			fpReport{"xss", []int64{6}, get("/search", "q")}},
		{"one asset and two",
			fpReport{"xss", a5, get("/search", "q")},
			fpReport{"xss", []int64{5, 6}, get("/search", "q")}},
		{"httponly and secure qualifiers",
			fpReport{"Insecure Cookie (missing HttpOnly)", a5, FindingLocation{Method: "POST", Path: "/login", Parameter: "session"}},
			fpReport{"Insecure Cookie (missing Secure)", a5, FindingLocation{Method: "POST", Path: "/login", Parameter: "session"}}},
		{"reflected and stored qualifiers",
			fpReport{"Cross-Site Scripting (Reflected)", a5, get("/search", "q")},
			fpReport{"Cross-Site Scripting (Stored)", a5, get("/search", "q")}},
		{"jwt qualifiers",
			fpReport{"JWT Vulnerability (alg none)", a5, get("/api/me", "Authorization")},
			fpReport{"JWT Vulnerability (weak secret)", a5, get("/api/me", "Authorization")}},
		{"cors qualifiers",
			fpReport{"CORS Misconfiguration (arbitrary origin)", a5, get("/api/account", "Origin")},
			fpReport{"CORS Misconfiguration (null origin)", a5, get("/api/account", "Origin")}},
		{"long word-only route segments",
			fpReport{"user enumeration", a5, FindingLocation{Method: "POST", Path: "/auth/request-password-reset-link", Parameter: "email"}},
			fpReport{"user enumeration", a5, FindingLocation{Method: "POST", Path: "/auth/resend-verification-email-link", Parameter: "email"}}},
		{"open redirects through different routes",
			fpReport{"open redirect", a5, get("https://app.test/r/https://evil.test", "next")},
			fpReport{"open redirect", a5, get("https://app.test/go/https://other.test", "next")}},
		{"embedded url is not the root",
			fpReport{"open redirect", a5, get("/r/https://evil.test", "next")},
			fpReport{"open redirect", a5, get("/", "next")}},
		{"proxy and fetch routes with one embedded url",
			fpReport{"ssrf", a5, get("/proxy/http://x/y", "")},
			fpReport{"ssrf", a5, get("/fetch/http://x/y", "")}},
		{"payload-looking paths are separate routes",
			fpReport{"path traversal", a5, get("/static/etc/passwd", "")},
			fpReport{"path traversal", a5, get("/static/tmp", "")}},
	}
	for _, c := range cases {
		ka, kb := c.a.key(), c.b.key()
		if ka == "" || kb == "" {
			t.Errorf("%s: want both keyed, got %q and %q", c.name, ka, kb)
		} else if ka == kb {
			t.Errorf("%s: one key %q for two different findings", c.name, ka)
		}
	}
}

func TestFindingFingerprintNeedsVulnclassAssetsMethodAndPath(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]fpReport{
		"no vulnclass":   {"", []int64{5}, get("/search", "q")},
		"no assets":      {"xss", nil, get("/search", "q")},
		"no method":      {"xss", []int64{5}, FindingLocation{Path: "/search", Parameter: "q"}},
		"no path":        {"xss", []int64{5}, FindingLocation{Method: "GET", Parameter: "q"}},
		"blank path":     {"xss", []int64{5}, get("  ", "q")},
		"only operation": {"idor", []int64{5}, FindingLocation{Operation: "user", Parameter: "id"}},
	} {
		if k := r.key(); k != "" {
			t.Errorf("%s: got key %q, want none", name, k)
		}
	}
}

func TestFindingLocationNormalized(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"https://shop.test/Search/?q=1#top":    "/search",
		"search":                               "/search",
		"//search":                             "/search",
		"///api//v1/":                          "/api//v1",
		"/auth/request-password-reset-link":    "/auth/request-password-reset-link",
		"/files/A1B2C3D4E5F6G7H8I9J0K1L2M3":    "/files/{id}",
		"/blobs/DEADBEEFDEADBEEF":              "/blobs/{id}",
		"https://shop.test/a%2Fb%20c":          "/a%2fb%20c",
		"/a%2541":                              "/a%2541",
		"http://shop.test?next=/admin":         "/",
		"HTTPS://App.test/X":                   "/x",
		"https://app.test/r/https://evil.test": "/r/https://evil.test",
		"/r/https://evil.test":                 "/r/https://evil.test",
		"/proxy/http://x/y":                    "/proxy/http://x/y",
		"/":                                    "/",
		"https://shop.test":                    "/",
		"/api/users/12/orders/{orderId}":       "/api/users/{id}/orders/{id}",
		"/api/v2/users/:id":                    "/api/v2/users/{id}",
		"users/:id?x=1":                        "/users/{id}",
	}
	for in, want := range cases {
		l := FindingLocation{Method: "get", Path: in, Parameter: " Q ", Operation: " User "}.Normalized()
		if l.Path != want || l.Method != "GET" || l.Parameter != "q" || l.Operation != "user" {
			t.Errorf("%q normalized to %+v, want path %q", in, l, want)
		}
		if again := l.Normalized(); again != l {
			t.Errorf("%q: normalizing twice gave %+v, then %+v", in, l, again)
		}
	}
}

func TestFingerprintVulnClass(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"IDOR": "idor",
		"Insecure Direct Object Reference (IDOR)":  "idor",
		"Broken Object Level Authorization (BOLA)": "idor",
		"Cross-Site Scripting (Stored)":            "xss/stored",
		"Insecure Cookie (missing HttpOnly)":       "insecurecookie/missinghttponly",
		"SQL injection (error-based)":              "sqli/errorbased",
		"XSS ()":                                   "xss",
		"(XSS)":                                    "xss",
		"JWT (alg (none))":                         "jwt/algnone",
		"XSS (CWE-79)":                             "xss",
		"XSS (High)":                               "xss",
		"XSS (informational)":                      "xss",
		"SQL Injection (OWASP A03:2021)":           "sqli",
		"SQL Injection (A3)":                       "sqli",
		"SQL Injection (A03:2021 blind)":           "sqli/a032021blind",
	} {
		if got := fingerprintVulnClass(in); got != want {
			t.Errorf("fingerprintVulnClass(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindingLocationString(t *testing.T) {
	t.Parallel()
	cases := []struct {
		loc  FindingLocation
		want string
	}{
		{FindingLocation{}, ""},
		{get("/api/users/{id}", "id"), "GET /api/users/{id} (parameter id)"},
		{get("/search", ""), "GET /search"},
		{FindingLocation{Method: "POST", Path: "/graphql", Operation: "user", Parameter: "id"}, "POST /graphql (operation user, parameter id)"},
		{FindingLocation{Path: "/login"}, "/login"},
		{FindingLocation{Parameter: "authorization"}, "parameter authorization"},
	}
	for _, c := range cases {
		if got := c.loc.String(); got != c.want {
			t.Errorf("%+v.String() = %q, want %q", c.loc, got, c.want)
		}
	}
}
