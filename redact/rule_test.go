package redact

import (
	"strings"
	"testing"
)

func TestParseTOML(t *testing.T) {
	t.Parallel()
	rules, err := ParseTOML([]byte(`
[[rules]]
id = "api-key"
in = ["header", "query"]
keys = ["x-api-key", "*token*"]
except_keys = ["csrf_token"]
action = "partial"
keep_start = 3
keep_end = 2

[[rules]]
id = "internal"
allow = true
in = ["body:json"]
json_paths = ["meta.public"]
enabled = false
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 {
		t.Fatalf("got %d rules, want 2", len(rules))
	}
	r := rules[0]
	if r.ID != "api-key" || r.Action != ActionPartial || r.KeepStart != 3 || r.KeepEnd != 2 || len(r.Keys) != 2 || r.ExceptKeys[0] != "csrf_token" {
		t.Errorf("first rule parsed as %+v", r)
	}
	if !rules[1].Allow || rules[1].enabled() {
		t.Errorf("second rule parsed as %+v", rules[1])
	}
	if _, err := Compile(rules, Options{}); err != nil {
		t.Errorf("compile: %v", err)
	}
}

func TestParseJSON(t *testing.T) {
	t.Parallel()
	rules, err := ParseJSON([]byte(`{"rules":[{"id":"pw","in":["body:form"],"keys":["password"],"action":"length"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].Action != ActionLength {
		t.Fatalf("parsed %+v", rules)
	}
}

func TestParseUnknownKeys(t *testing.T) {
	t.Parallel()
	if _, err := ParseTOML([]byte("[[rules]]\nid = \"a\"\nin = [\"header\"]\nkey = [\"x\"]\n")); err == nil || !strings.Contains(err.Error(), "rules.key") {
		t.Errorf("TOML typo: err = %v, want unknown key rules.key", err)
	}
	if _, err := ParseJSON([]byte(`{"rules":[{"id":"a","in":["header"],"key":["x"]}]}`)); err == nil || !strings.Contains(err.Error(), "key") {
		t.Errorf("JSON typo: err = %v, want unknown field", err)
	}
	if _, err := ParseJSON([]byte(`{"rules":[]} {}`)); err == nil {
		t.Error("JSON trailing data accepted")
	}
}

func TestCompileErrors(t *testing.T) {
	t.Parallel()
	off := false
	long := strings.Repeat("a", MaxPatternSize+1)
	cases := []struct {
		name string
		rule Rule
		want string
	}{
		{"no id", Rule{In: []string{"header"}}, "id is required"},
		{"bad id", Rule{ID: "a b", In: []string{"header"}}, "id may hold"},
		{"no location", Rule{ID: "a"}, "at least one location"},
		{"unknown location", Rule{ID: "a", In: []string{"bodyy"}}, `unknown location "bodyy"`},
		{"planned location", Rule{ID: "a", In: []string{"body:xml"}}, `"body:xml" is not supported yet`},
		{"planned tcp", Rule{ID: "a", In: []string{"tcp"}}, "not supported yet"},
		{"keys on url", Rule{ID: "a", In: []string{"url"}, Keys: []string{"x"}}, `do not apply to location "url"`},
		{"keys on body", Rule{ID: "a", In: []string{"body"}, ExceptKeys: []string{"x"}}, `do not apply to location "body"`},
		{"empty glob", Rule{ID: "a", In: []string{"header"}, Keys: []string{" "}}, "empty pattern"},
		{"json_paths elsewhere", Rule{ID: "a", In: []string{"body:json", "header"}, JSONPaths: []string{"a"}}, "json_paths apply only"},
		{"recursive descent", Rule{ID: "a", In: []string{"body:json"}, JSONPaths: []string{"a..b"}}, "recursive descent"},
		{"bad index", Rule{ID: "a", In: []string{"body:json"}, JSONPaths: []string{"a[x]"}}, "use [*], [n]"},
		{"unclosed bracket", Rule{ID: "a", In: []string{"body:json"}, JSONPaths: []string{"a[1"}}, "unclosed"},
		{"unterminated quote", Rule{ID: "a", In: []string{"body:json"}, JSONPaths: []string{"['a"}}, "unterminated"},
		{"bad regex", Rule{ID: "a", In: []string{"body"}, Regex: "("}, "regex:"},
		{"long regex", Rule{ID: "a", In: []string{"body"}, Regex: long}, "longer than"},
		{"group out of range", Rule{ID: "a", In: []string{"body"}, Regex: "a(b)", Group: 2}, "not a group"},
		{"group without regex", Rule{ID: "a", In: []string{"body"}, Group: 1}, "group needs a regex"},
		{"empty value", Rule{ID: "a", In: []string{"body"}, Values: []string{""}}, "empty value"},
		{"min_length without values", Rule{ID: "a", In: []string{"body"}, MinLength: 3}, "min_length needs values"},
		{"unknown action", Rule{ID: "a", In: []string{"body"}, Action: "erase"}, "unknown action"},
		{"drop url", Rule{ID: "a", In: []string{"url"}, Action: ActionDrop}, "drop cannot"},
		{"drop path", Rule{ID: "a", In: []string{"url.path"}, Action: ActionDrop}, "drop cannot"},
		{"keep on mask", Rule{ID: "a", In: []string{"body"}, KeepStart: 2}, "only to the partial"},
		{"negative keep", Rule{ID: "a", In: []string{"body"}, Action: ActionPartial, KeepEnd: -1}, "must not be negative"},
		{"marker on hash", Rule{ID: "a", In: []string{"body"}, Action: ActionLength, Marker: "x"}, "marker applies only"},
		{"allow with action", Rule{ID: "a", In: []string{"body"}, Allow: true, Action: ActionMask}, "allow rules take no action"},
		{"hash without key", Rule{ID: "a", In: []string{"body"}, Action: ActionHash}, "needs a redaction key"},
		{"unknown builtin", Rule{ID: "builtin.nope", In: []string{"body"}}, "no builtin rule"},
		{"replace artex", Rule{ID: "builtin.artex.headers", In: []string{"header"}, Keys: []string{"x"}}, "cannot be replaced or disabled"},
		{"disable artex", Rule{ID: "builtin.artex.cookie", Enabled: &off}, "cannot be replaced or disabled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Compile([]Rule{tc.rule}, Options{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCompileDuplicateID(t *testing.T) {
	t.Parallel()
	r := Rule{ID: "a", In: []string{"body"}}
	if _, err := Compile([]Rule{r, r}, Options{}); err == nil || !strings.Contains(err.Error(), "duplicate id") {
		t.Errorf("err = %v, want duplicate id", err)
	}
}

func TestCompileDisabledRuleNotValidated(t *testing.T) {
	t.Parallel()
	off := false
	if _, err := Compile([]Rule{{ID: "half-written", Enabled: &off}}, Options{}); err != nil {
		t.Errorf("a disabled rule was validated: %v", err)
	}
}

func TestGlobMatch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		pattern, s string
		want       bool
	}{
		{"password", "Password", true},
		{"*token*", "X-Access-Token-Id", true},
		{"*token", "token", true},
		{"tok?n", "TOKEN", true},
		{"tok?n", "toon", false},
		{"api_*", "api_key", true},
		{"api_*", "xapi_key", false},
		{"*", "", true},
		{"a*b*c", "aXXbYYc", true},
		{"a*b*c", "aXXbYY", false},
	}
	for _, tc := range cases {
		if got := globMatch(strings.ToLower(tc.pattern), tc.s); got != tc.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", tc.pattern, tc.s, got, tc.want)
		}
	}
}

func TestParseJSONPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want []pathSeg
	}{
		{"a.b", []pathSeg{{key: "a"}, {key: "b"}}},
		{"$.a", []pathSeg{{key: "a"}}},
		{"a[*].b", []pathSeg{{key: "a"}, {any: true}, {key: "b"}}},
		{"a.*", []pathSeg{{key: "a"}, {any: true}}},
		{"a[2]", []pathSeg{{key: "a"}, {idx: 2, isIdx: true}}},
		{"['a.b'].c", []pathSeg{{key: "a.b"}, {key: "c"}}},
		{`a["x]y"]`, []pathSeg{{key: "a"}, {key: "x]y"}}},
		{`['it\'s']`, []pathSeg{{key: "it's"}}},
		{"[0]", []pathSeg{{idx: 0, isIdx: true}}},
	}
	for _, tc := range cases {
		got, err := parseJSONPath(tc.in)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("%q = %+v, want %+v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%q = %+v, want %+v", tc.in, got, tc.want)
				break
			}
		}
	}
	for _, bad := range []string{"", "$", "a.", "a[", "a[-1]"} {
		if _, err := parseJSONPath(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
