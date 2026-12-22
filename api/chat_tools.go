package api

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// fetchHostName is a host name as WebFetch rules match it: ASCII, since they
// see the punycode form, without a port, which they never see, and with a
// dot, since WebFetch refuses names that have none.
var fetchHostName = regexp.MustCompile(`^(?:[A-Za-z0-9_](?:[A-Za-z0-9_-]*[A-Za-z0-9])?\.)+[A-Za-z](?:[A-Za-z0-9-]*[A-Za-z0-9])?$`)

// ParseChatAllowedTools reads ARTEX_CHAT_ALLOWED_TOOLS: a comma-separated
// list of extra tools web UI chat conversations may use without asking. It
// accepts only tools that run no commands and touch no files, since claude
// runs as the server's user, and a bare Read or Write rule covers the whole
// host. ARTEX_CHAT_SHELL alone decides Bash.
func ParseChatAllowedTools(v string) ([]string, error) {
	var out []string
	for _, t := range strings.Split(v, ",") {
		t = strings.TrimSpace(t)
		switch t {
		case "":
			continue
		case "WebSearch", "WebFetch", "TodoWrite":
		default:
			host, ok := fetchRuleHost(t)
			if !ok {
				return nil, fmt.Errorf("ARTEX_CHAT_ALLOWED_TOOLS: %q is not accepted; it takes WebSearch, WebFetch, WebFetch(domain:HOST), where HOST is one full host name or IPv4 address without a wildcard or port, and TodoWrite (ARTEX_CHAT_SHELL decides Bash)", t)
			}
			t = "WebFetch(domain:" + strings.ToLower(host) + ")"
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out, nil
}

// fetchRuleHost is the host of a WebFetch(domain:HOST) rule. Claude Code
// reads WebFetch() as every host, and * in a host as a wildcard, so neither
// is one.
func fetchRuleHost(rule string) (string, bool) {
	host, ok := strings.CutPrefix(rule, "WebFetch(domain:")
	if !ok {
		return "", false
	}
	if host, ok = strings.CutSuffix(host, ")"); !ok {
		return "", false
	}
	ip, err := netip.ParseAddr(host)
	return host, fetchHostName.MatchString(host) || err == nil && ip.Is4()
}

// SetAllowedTools adds tools that conversations may use without asking, on
// top of the ARTEX tools and, with the shell on, Bash. Every call still goes
// through the PreToolUse hook, so Intercept rules apply to them.
func (r *Runner) SetAllowedTools(tools []string) {
	r.extraTools = tools
}
