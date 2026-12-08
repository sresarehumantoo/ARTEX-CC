package traffic

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// EgressPolicy is what the recording proxy does with a request to a host
// outside the engagement scope (ARTEX_EGRESS_POLICY).
type EgressPolicy string

const (
	// EgressAlert lets the request through and raises a scope.out alert.
	EgressAlert EgressPolicy = "alert"
	// EgressBlock answers 403 and raises the alert.
	EgressBlock EgressPolicy = "block"
	// EgressObserve lets the request through and only marks its record.
	EgressObserve EgressPolicy = "observe"
)

// ParseEgressPolicy reads ARTEX_EGRESS_POLICY; empty is EgressAlert.
func ParseEgressPolicy(s string) (EgressPolicy, error) {
	switch p := EgressPolicy(strings.ToLower(strings.TrimSpace(s))); p {
	case "":
		return EgressAlert, nil
	case EgressAlert, EgressBlock, EgressObserve:
		return p, nil
	}
	return "", fmt.Errorf("ARTEX_EGRESS_POLICY must be alert, block or observe, not %q", s)
}

// EgressAllowList reads ARTEX_EGRESS_ALLOW: host, host:port or *.domain
// entries separated by commas or white space, or, when the value is a path,
// the entries in that file, where # starts a comment.
func EgressAllowList(v string) ([]string, error) {
	if strings.ContainsAny(v, `/\`) {
		b, err := os.ReadFile(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("ARTEX_EGRESS_ALLOW: %w", err)
		}
		lines := strings.Split(string(b), "\n")
		for i, line := range lines {
			lines[i], _, _ = strings.Cut(line, "#")
		}
		v = strings.Join(lines, "\n")
	}
	entries := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	for _, e := range entries {
		if strings.Contains(e, "/") || strings.Contains(strings.TrimPrefix(e, "*."), "*") {
			return nil, fmt.Errorf("ARTEX_EGRESS_ALLOW: %q is not a host, host:port or *.domain", e)
		}
	}
	return entries, nil
}

// ScopeFunc reports whether host, a name or IP address without a port, is in
// the engagement scope, and the scope rule that matched it, if any.
type ScopeFunc func(host string) (inScope bool, rule string)

type egressConfig struct {
	policy EgressPolicy
	allow  hostMatcher
}

// SetEgressPolicy sets what the proxy does with a request to a host outside
// the scope, and the hosts it never flags. Until it is called the policy is
// EgressAlert, with no hosts allowed.
func (t *Traffic) SetEgressPolicy(p EgressPolicy, allow []string) {
	t.egressPolicy.Store(&egressConfig{policy: p, allow: newHostMatcher(allow)})
}

// SetScope sets the scope the proxy checks each destination against,
// replaced whole when the scope changes. Nil checks nothing: no record
// carries the scope fields and nothing is flagged or blocked.
func (t *Traffic) SetScope(fn ScopeFunc) {
	if fn == nil {
		t.scope.Store(nil)
		return
	}
	t.scope.Store(&fn)
}

// artex.destination_class and artex.policy_action values.
const (
	destTarget = "target"
	destInfra  = "infra"
	destOther  = "other"

	actionObserve = "observe"
	actionFlag    = "flag"
	actionBlock   = "block"
)

// egressBlockedMessage is the body of a response the egress policy blocks,
// the same for every host, so it tells the client nothing of the scope.
const egressBlockedMessage = "blocked by egress policy: host not in scope"

var scopeOutRule = audit.Rule{Name: "scope.out", Description: "Request to a host outside the scope", Category: "scope"}

type egressVerdict struct {
	checked bool
	inScope bool
	rule    string
	class   string
	action  string
}

// egressVerdict is what the scope and the egress policy make of a request to
// host:port; unchecked when no scope is set.
func (t *Traffic) egressVerdict(host string, port int) egressVerdict {
	fn := t.scope.Load()
	if fn == nil || host == "" {
		return egressVerdict{}
	}
	in, rule := (*fn)(host)
	v := egressVerdict{checked: true, inScope: in, rule: rule, class: destTarget, action: actionObserve}
	if in {
		return v
	}
	cfg := t.egressPolicy.Load()
	if cfg != nil && cfg.allow.match(&url.URL{Host: net.JoinHostPort(host, strconv.Itoa(port))}) {
		v.class = destInfra
		return v
	}
	v.class = destOther
	switch {
	case cfg == nil || cfg.policy == EgressAlert:
		v.action = actionFlag
	case cfg.policy == EgressBlock:
		v.action = actionBlock
	}
	return v
}

func (v egressVerdict) addAttrs(attrs map[string]any) {
	if !v.checked {
		return
	}
	attrs["artex.in_scope"] = v.inScope
	attrs["artex.destination_class"] = v.class
	attrs["artex.policy_action"] = v.action
	if v.rule != "" {
		attrs["artex.scope_rule"] = v.rule
	}
}

// checkEgress applies the egress policy to a request for host:port that attr
// sent, raising scope.out for a destination the policy flags or blocks, and
// reports whether it blocks the request.
func (t *Traffic) checkEgress(host string, port int, attr Attribution) bool {
	v := t.egressVerdict(host, port)
	if v.action != actionFlag && v.action != actionBlock {
		return false
	}
	t.alertScope(host, port, v, attr)
	return v.action == actionBlock
}

// blockEgress answers a plain-HTTP request the egress policy blocks with 403,
// and reports whether it did. A request inside a tunnel goes to the server
// its CONNECT named, which admitConnect checked, and Anthropic hosts are
// never checked.
func (t *Traffic) blockEgress(f *mproxy.Flow) bool {
	if t.inTunnel(f) || t.anthropicOwns(f) {
		return false
	}
	u := f.Request.URL
	if !t.checkEgress(u.Hostname(), portOf(u), t.attributionOf(f)) {
		return false
	}
	f.Response = &mproxy.Response{
		StatusCode: http.StatusForbidden,
		Header:     http.Header{"Content-Type": {"text/plain; charset=utf-8"}},
		Body:       []byte(egressBlockedMessage + "\n"),
	}
	return true
}

func (t *Traffic) inTunnel(f *mproxy.Flow) bool {
	if f.ConnContext == nil || f.ConnContext.ClientConn == nil {
		return false
	}
	v, ok := t.conns.Load(f.ConnContext.ClientConn)
	return ok && v.(*connAttr).tunnel
}

// alertScope writes a scope.out alert to the target stream. The audit log
// deduplicates it per identity and registered domain, so a busy host outside
// the scope raises one record an hour with a count.
func (t *Traffic) alertScope(host string, port int, v egressVerdict, attr Attribution) {
	ref := t.auditor.Load()
	if ref == nil {
		return
	}
	attrs := map[string]any{}
	v.addAttrs(attrs)
	serverAttrs(attrs, host, port)
	attributionAttrs(attrs, attr)
	reason := host + " is outside the scope"
	if v.action == actionBlock {
		reason += ", blocked"
	}
	a := audit.Alert{Rule: scopeOutRule, Severity: audit.AlertWarning, Reason: reason, Domain: audit.RegisteredDomain(host), Attrs: attrs}
	if attr.TagValid != nil && *attr.TagValid {
		a.Identity = attr.Identity
	}
	if err := ref.e.Alert(audit.StreamTarget, a); err != nil && !errors.Is(err, audit.ErrClosed) {
		slog.Warn("could not record an out-of-scope request in the audit log", "host", host, "err", err)
	}
}
