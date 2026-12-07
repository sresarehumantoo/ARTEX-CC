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
		" WebSearch , WebFetch,WebSearch ":  {"WebSearch", "WebFetch"},
		"WebFetch(domain:docs.example.com)": {"WebFetch(domain:docs.example.com)"},
	} {
		got, err := ParseChatAllowedTools(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("ParseChatAllowedTools(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"Bash", "Bash(nmap:*)", "WebSearch,Bash", "mcp__other__x", "Web Search", "WebFetch(a(b))", "--dangerously-skip-permissions", "WebFetch("} {
		if got, err := ParseChatAllowedTools(bad); err == nil {
			t.Errorf("ParseChatAllowedTools(%q) = %v, want an error", bad, got)
		}
	}
}

func TestRunnerPassesExtraAllowedTools(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "args")
	bin := writeFakeClaude(t, `for a in "$@"; do printf '%s\n' "$a"; done > '`+out+`.tmp'; mv '`+out+`.tmp' '`+out+`'; cat >/dev/null`+"\n")
	r := NewRunner(bin, "/tmp/mcp.json", dir, 1)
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
	args := strings.Split(strings.TrimSpace(string(b)), "\n")
	i := slices.Index(args, "--allowedTools")
	if i < 0 || i+3 >= len(args) || !slices.Equal(args[i+1:i+4], []string{"mcp__artex__*", "WebSearch", "WebFetch"}) || i+4 >= len(args) || !strings.HasPrefix(args[i+4], "-") {
		t.Fatalf("args = %v, want --allowedTools mcp__artex__* WebSearch WebFetch followed by a flag", args)
	}
}
