package traffic

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"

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

// EgressAllowList reads ARTEX_EGRESS_ALLOW: host, host:port, *.domain, IP
// address or CIDR entries separated by commas or white space, where #
// starts a comment, or, when the value is a single path, the entries in
// that file. Unicode names come back in their ASCII form.
func EgressAllowList(v string) ([]string, error) {
	v = strings.TrimSpace(v)
	if strings.ContainsAny(v, `/\`) && !strings.ContainsAny(v, ", \t\n#") {
		if _, err := netip.ParsePrefix(v); err != nil {
			b, err := os.ReadFile(v)
			if err != nil {
				return nil, fmt.Errorf("ARTEX_EGRESS_ALLOW: %q is neither a host, host:port, *.domain, IP address or CIDR nor a readable file: %w", v, err)
			}
			v = string(b)
		}
	}
	var entries []string
	for _, line := range strings.Split(v, "\n") {
		line, _, _ = strings.Cut(line, "#")
		for _, e := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
			n, ok := allowEntry(e)
			if !ok {
				return nil, fmt.Errorf("ARTEX_EGRESS_ALLOW: %q is not a host, host:port, *.domain, IP address or CIDR", e)
			}
			entries = append(entries, n)
		}
	}
	return entries, nil
}

// allowEntry is e checked and normalized as an allow-list entry.
func allowEntry(e string) (string, bool) {
	if p, err := netip.ParsePrefix(e); err == nil {
		return p.Masked().String(), true
	}
	if a, err := netip.ParseAddr(strings.Trim(e, "[]")); err == nil {
		return a.String(), true
	}
	host, port, err := net.SplitHostPort(e)
	if err != nil {
		host, port = e, ""
	} else if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strings.HasPrefix(host, "*.") {
		return "", false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return net.JoinHostPort(host, port), true
	}
	wild := strings.HasPrefix(host, "*.")
	name := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(host, "*."), "."))
	if name == "" || strings.ContainsAny(name, "*/:[]") {
		return "", false
	}
	if a, err := idna.Lookup.ToASCII(name); err == nil {
		name = a
	}
	if wild {
		return "*." + name, true
	}
	if port != "" {
		return net.JoinHostPort(name, port), true
	}
	return name, true
}

// ScopeCheck is what the engagement scope makes of a host.
type ScopeCheck struct {
	InScope bool
	// Rule is the scope rule that matched, if any.
	Rule string
	// Open is set when the engagement has no host scope at all, which puts
	// every host in scope except under EgressBlock, where it puts none in.
	Open bool
	// Stale is set when the scope is not the active engagement's, as while a
	// switch to another one is read: nothing is checked, except under
	// EgressBlock, where nothing is in scope.
	Stale bool
}

// ScopeFunc checks host, a name or IP address without a port, against the
// engagement scope.
type ScopeFunc func(host string) ScopeCheck

type egressConfig struct {
	policy EgressPolicy
	allow  hostMatcher
	nets   []netip.Prefix
}

func (c *egressConfig) allows(host string, port int) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		for _, n := range c.nets {
			if n.Contains(a.Unmap()) {
				return true
			}
		}
	}
	return c.allow.match(&url.URL{Host: net.JoinHostPort(host, strconv.Itoa(port))})
}

// SetEgressPolicy sets what the proxy does with a request to a host outside
// the scope, and the hosts, as EgressAllowList returns them, it never flags.
// Until it is called the policy is EgressAlert, with no hosts allowed.
func (t *Traffic) SetEgressPolicy(p EgressPolicy, allow []string) {
	c := &egressConfig{policy: p}
	var hosts []string
	for _, e := range allow {
		if n, err := netip.ParsePrefix(e); err == nil {
			c.nets = append(c.nets, n)
		} else {
			hosts = append(hosts, e)
		}
	}
	c.allow = newHostMatcher(hosts)
	t.egressPolicy.Store(c)
}

// SetScope sets the scope the proxy checks each destination against,
// replaced whole when the scope changes. Without one, nothing is checked,
// except under EgressBlock, which then blocks every host it does not allow,
// as it does when the scope is Open or Stale.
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
	// host and port are where the request was sent, when gateRequest set
	// them; its record reports them as server.address and server.port.
	host    string
	port    int
	checked bool
	inScope bool
	rule    string
	class   string
	action  string
}

// egressVerdict is what the scope and the egress policy make of a request to
// host:port; unchecked when no scope is set and the policy does not block.
func (t *Traffic) egressVerdict(host string, port int) egressVerdict {
	cfg := t.egressPolicy.Load()
	if cfg == nil {
		cfg = &egressConfig{policy: EgressAlert}
	}
	if host == "" {
		if cfg.policy == EgressBlock {
			return egressVerdict{checked: true, class: destOther, action: actionBlock}
		}
		return egressVerdict{}
	}
	sc := ScopeCheck{Stale: true}
	if fn := t.scope.Load(); fn != nil {
		sc = (*fn)(host)
	}
	if sc.Stale && cfg.policy != EgressBlock {
		return egressVerdict{}
	}
	if (sc.Stale || sc.Open) && cfg.policy == EgressBlock {
		sc = ScopeCheck{}
	}
	v := egressVerdict{checked: true, inScope: sc.InScope, rule: sc.Rule, class: destTarget, action: actionObserve}
	if sc.InScope {
		return v
	}
	if cfg.allows(host, port) {
		v.class = destInfra
		return v
	}
	v.class = destOther
	switch cfg.policy {
	case EgressAlert:
		v.action = actionFlag
	case EgressBlock:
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

// checkEgress applies the egress policy to a CONNECT, HTTP or SOCKS5, for
// host:port that attr sent, raising scope.out for a destination the policy
// flags or blocks, and returns its verdict.
func (t *Traffic) checkEgress(host string, port int, attr Attribution) egressVerdict {
	v := t.egressVerdict(host, port)
	if v.action == actionFlag || v.action == actionBlock {
		t.alertScope(host, port, v, attr)
	}
	return v
}

// egressKey carries a request's egressVerdict in its context to its record.
type egressKey struct{}

// gateRequest applies the egress policy to a request other than a CONNECT,
// on the host it is sent to, answers it with 403 when the policy blocks it
// and reports whether it did. A flag for the CONNECT target of the tunnel the
// request is in, which admitConnect alerted on, is not raised again. A
// request sent to an Anthropic host is not checked.
func (t *Traffic) gateRequest(f *mproxy.Flow) bool {
	host, port, connect := t.destination(f)
	if t.anthropicMatch(&url.URL{Host: net.JoinHostPort(host, strconv.Itoa(port))}) {
		return false
	}
	v := t.egressVerdict(host, port)
	v.host, v.port = host, port
	if raw := f.Request.Raw(); raw != nil {
		*raw = *raw.WithContext(context.WithValue(raw.Context(), egressKey{}, v))
	}
	if v.action == actionBlock || (v.action == actionFlag && !sameAuthority(connect, host, port)) {
		t.alertScope(host, port, v, t.attributionOf(f))
	}
	if v.action != actionBlock {
		return false
	}
	f.Response = &mproxy.Response{
		StatusCode: http.StatusForbidden,
		Header:     http.Header{"Content-Type": {"text/plain; charset=utf-8"}},
		Body:       []byte(egressBlockedMessage + "\n"),
	}
	return true
}

// destination is the host and port f's request is sent to, and the CONNECT
// authority of the tunnel it is in, "" when it is in none. Inside an
// intercepted tunnel that is the CONNECT target, whatever the Host header
// or :authority names, except for three requests go-mitmproxy sends
// elsewhere: a WebSocket upgrade, dialed afresh to its Host header's host
// (port 443 unless it names one); an absolute http:// URL inside a TLS
// tunnel, sent over a connection of its own; and a plain-HTTP request naming
// another host, which otherUpstream sends over a separate client.
func (t *Traffic) destination(f *mproxy.Flow) (host string, port int, connect string) {
	u := f.Request.URL
	connect = t.tunnelConnect(f)
	if connect == "" {
		return u.Hostname(), portOf(u), ""
	}
	if wsUpgrade(f.Request.Header) {
		ws := &url.URL{Scheme: "wss", Host: u.Host}
		if raw := f.Request.Raw(); raw != nil && raw.Host != "" {
			ws.Host = raw.Host
		}
		return ws.Hostname(), portOf(ws), connect
	}
	if (f.ConnContext.ClientConn.Tls && strings.EqualFold(u.Scheme, "http")) || otherUpstream(f) {
		return u.Hostname(), portOf(u), connect
	}
	h, p, err := net.SplitHostPort(connect)
	if err != nil {
		return u.Hostname(), portOf(u), connect
	}
	n, _ := strconv.Atoi(p)
	return h, n, connect
}

// wsUpgrade reports whether h asks for a WebSocket upgrade as go-mitmproxy
// tells one, which it hands to its own WebSocket dialer.
func wsUpgrade(h http.Header) bool {
	return strings.EqualFold(h.Get("Connection"), "Upgrade") && strings.EqualFold(h.Get("Upgrade"), "websocket")
}

// egressOf is the verdict gateRequest kept for f's request.
func egressOf(f *mproxy.Flow) egressVerdict {
	if f == nil || f.Request == nil {
		return egressVerdict{}
	}
	if raw := f.Request.Raw(); raw != nil {
		v, _ := raw.Context().Value(egressKey{}).(egressVerdict)
		return v
	}
	return egressVerdict{}
}

// tunnelConnect is the CONNECT authority of the tunnel f is in, "" when it
// is in none.
func (t *Traffic) tunnelConnect(f *mproxy.Flow) string {
	if f.ConnContext == nil || f.ConnContext.ClientConn == nil {
		return ""
	}
	if v, ok := t.conns.Load(f.ConnContext.ClientConn); ok && v.(*connAttr).tunnel {
		return v.(*connAttr).connect
	}
	return ""
}

func sameAuthority(hostport, host string, port int) bool {
	h, p, err := net.SplitHostPort(hostport)
	if err != nil || p != strconv.Itoa(port) {
		return false
	}
	return strings.EqualFold(strings.TrimSuffix(h, "."), strings.TrimSuffix(host, "."))
}

// alertScope writes a scope.out alert to the target stream. The audit log
// deduplicates it per identity, policy action and registered domain, or for
// a host without one, its hostGroup, so a busy host outside the scope raises
// one record an hour with a count and the distinct hosts it stands for.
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
	if host == "" {
		reason = "a destination with no host is outside the scope"
	}
	if v.action == actionBlock {
		reason += ", blocked"
	}
	a := audit.Alert{Rule: scopeOutRule, Severity: audit.AlertWarning, Reason: reason, Domain: audit.RegisteredDomain(host), Variant: v.action, Host: canonicalHost(host), Attrs: attrs}
	if a.Domain == "" && host != "" {
		a.Variant, a.CoarseVariant = v.action+"\x00"+hostGroup(host), v.action
	}
	if attr.TagValid != nil && *attr.TagValid {
		a.Identity = attr.Identity
	}
	if err := ref.e.Alert(audit.StreamTarget, a); err != nil && !errors.Is(err, audit.ErrClosed) {
		slog.Warn("could not record an out-of-scope request in the audit log", "host", host, "err", err)
	}
}

// canonicalHost is host as scope.out alerts count it among the distinct
// hosts of their key: lowercase, without a trailing dot, and an IP address in
// its canonical form.
func canonicalHost(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if a, err := netip.ParseAddr(host); err == nil {
		return a.String()
	}
	return host
}

// hostGroup is what scope.out alerts for host, which has no registered
// domain, are deduplicated on: its /24, or /64 for IPv6, so a sweep raises
// one alert per subnet rather than per address, or a single-label name
// itself, which names one machine as a registered domain does.
func hostGroup(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	a, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	a = a.Unmap().WithZone("")
	bits := 64
	if a.Is4() {
		bits = 24
	}
	p, _ := a.Prefix(bits)
	return p.String()
}
