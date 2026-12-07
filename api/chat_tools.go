package api

import (
	"fmt"
	"regexp"
	"strings"
)

// chatToolRe is a Claude Code permission rule: a tool name, optionally with
// a parenthesized specifier such as WebFetch(domain:example.com).
var chatToolRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\([^()]*\))?$`)

// ParseChatAllowedTools reads ARTEX_CHAT_ALLOWED_TOOLS: a comma-separated
// list of extra tools web UI chat conversations may use without asking,
// such as WebSearch or WebFetch. Bash is refused, since ARTEX_CHAT_SHELL
// decides it: granted here it would run as the server's user, outside the
// executor sandbox. MCP tools are refused too, since conversations load
// only the ARTEX server, whose tools are already allowed.
func ParseChatAllowedTools(v string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, t := range strings.Split(v, ",") {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		if !chatToolRe.MatchString(t) {
			return nil, fmt.Errorf("ARTEX_CHAT_ALLOWED_TOOLS: %q is not a tool name or permission rule such as WebSearch or WebFetch(domain:example.com)", t)
		}
		name, _, _ := strings.Cut(t, "(")
		switch {
		case name == "Bash":
			return nil, fmt.Errorf("ARTEX_CHAT_ALLOWED_TOOLS: %q is refused: ARTEX_CHAT_SHELL decides whether chat agents get Bash", t)
		case strings.HasPrefix(name, "mcp__"):
			return nil, fmt.Errorf("ARTEX_CHAT_ALLOWED_TOOLS: %q is refused: conversations load only the ARTEX MCP server, whose tools are already allowed", t)
		}
		seen[t] = true
		out = append(out, t)
	}
	return out, nil
}

// SetAllowedTools adds tools that conversations may use without asking, on
// top of the ARTEX tools and, with the shell on, Bash. Every call still goes
// through the PreToolUse hook, so Intercept rules apply to them.
func (r *Runner) SetAllowedTools(tools []string) {
	r.extraTools = tools
}
