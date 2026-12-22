package api

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseChatAllowedTools(t *testing.T) {
	for in, want := range map[string][]string{
		"":                                  nil,
		" , ":                               nil,
		"WebSearch":                         {"WebSearch"},
		"TodoWrite":                         {"TodoWrite"},
		" WebSearch , WebFetch,WebSearch ":  {"WebSearch", "WebFetch"},
		"WebFetch(domain:docs.example.com)": {"WebFetch(domain:docs.example.com)"},
		"WebFetch(domain:Docs.Example.COM),WebFetch(domain:docs.example.com)": {"WebFetch(domain:docs.example.com)"},
		"WebFetch(domain:a.example),WebFetch(domain:xn--bcher-kva.example)":   {"WebFetch(domain:a.example)", "WebFetch(domain:xn--bcher-kva.example)"},
		"WebFetch(domain:10.0.0.5)": {"WebFetch(domain:10.0.0.5)"},
	} {
		got, err := ParseChatAllowedTools(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("ParseChatAllowedTools(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{
		"Write", "Edit", "MultiEdit", "NotebookEdit", "Read", "Read(//**)", "Glob", "Grep",
		"Bash", "bash", "Bash(nmap:*)", "WebSearch,Bash", "Monitor", "PowerShell", "Agent", "Task",
		"mcp__other__x", "*", "Web Search", "websearch", "WebSearch()", "WebSearch(x)", "TodoWrite()",
		"--dangerously-skip-permissions", "WebSearch --dangerously-skip-permissions", "WebSearch\x00", "WebSearch\nBash",
		"WebFetch(", "WebFetch()", "WebFetch( )", "WebFetch(a(b))", "WebFetch(*)", "WebFetch(docs.example.com)",
		"WebFetch (domain:docs.example.com)", "WebFetch(domain:docs.example.com", "WebFetch(domain:docs.example.com) Bash",
		"WebFetch(Domain:docs.example.com)", "WebFetch(domain:a.example,domain:b.example)", "WebFetch(domain:a.example)(domain:b.example)",
		"WebFetch(domain:)", "WebFetch(domain: )", "WebFetch(domain:.)", "WebFetch(domain:*)", "WebFetch(domain:*.example.com)", "WebFetch(domain:docs.*.com)",
		"WebFetch(domain: docs.example.com)", "WebFetch(domain:docs.example.com )", "WebFetch(domain:docs example.com)",
		"WebFetch(domain:docs.example.com\n)", "WebFetch(domain:docs.example.com\x00)", "WebFetch(domain:docs\t.example.com)",
		"WebFetch(domain:docs.example.com:443)", "WebFetch(domain:docs.example.com.)", "WebFetch(domain:.example.com)", "WebFetch(domain:docs..example.com)",
		"WebFetch(domain:-a.example.com)", "WebFetch(domain:https://docs.example.com)", "WebFetch(domain:docs.example.com/x)", "WebFetch(domain:user@docs.example.com)",
		"WebFetch(domain:bücher.example)", "WebFetch(domain:docſ.example)", `WebFetch(domain:docs\.example.com)`,
		"WebFetch(domain:localhost)", "WebFetch(domain:10.0.5)", "WebFetch(domain:010.0.0.5)", "WebFetch(domain:10.0.0.0x5)", "WebFetch(domain:10.0.0.0/8)", "WebFetch(domain:::1)", "WebFetch(domain:[::1])",
	} {
		got, err := ParseChatAllowedTools(bad)
		if err == nil {
			t.Errorf("ParseChatAllowedTools(%q) = %v, want an error", bad, got)
		} else if msg := err.Error(); !strings.Contains(msg, "it takes WebSearch, WebFetch, WebFetch(domain:HOST), where HOST is one full host name or IPv4 address without a wildcard or port, and TodoWrite") {
			t.Errorf("ParseChatAllowedTools(%q) error %q does not list what is accepted", bad, msg)
		}
	}
}

func TestRunnerPassesExtraAllowedTools(t *testing.T) {
	for name, tc := range map[string]struct {
		shell               ShellConfig
		allowed, disallowed string
	}{
		"shell off": {ShellConfig{}, "mcp__artex__* WebSearch WebFetch", "Monitor,PowerShell,Bash,mcp__artex__capture_command_output"},
		"shell on":  {ShellConfig{Enabled: true, Capture: true}, "mcp__artex__* Bash WebSearch WebFetch", "Monitor,PowerShell"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "args")
			bin := writeFakeClaude(t, `for a in "$@"; do printf '%s\n' "$a"; done > '`+out+`.tmp'; mv '`+out+`.tmp' '`+out+`'; cat >/dev/null`+"\n")
			r := NewRunner(bin, "/tmp/mcp.json", dir, 1)
			if err := r.SetHooks("http://127.0.0.1:9400/runner/pretooluse"); err != nil {
				t.Fatal(err)
			}
			if err := r.SetShell(tc.shell); err != nil {
				t.Fatal(err)
			}
			r.SetAllowedTools([]string{"WebSearch", "WebFetch"})
			t.Cleanup(func() { r.StopAll(context.Background()) })
			a := New(&mockStore{}, nil, 1, 1, WithDataDir(dir), WithRunner(r))
			conv, err := a.chat.Create(CreateConversationRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Start(context.Background(), conv.ID, "", "", ""); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { b, _ := os.ReadFile(out); return len(b) > 0 })
			b, _ := os.ReadFile(out)
			for _, want := range []string{"--allowedTools " + tc.allowed + " --", "--disallowedTools " + tc.disallowed + " --"} {
				if args := strings.ReplaceAll(string(b), "\n", " "); !strings.Contains(args, want) {
					t.Errorf("args = %s, want %q", args, want)
				}
			}
		})
	}
}
