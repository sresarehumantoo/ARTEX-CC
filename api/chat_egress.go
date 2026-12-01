package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// Values of ARTEX_EXEC_EGRESS.
const (
	EgressOff   = "off"
	EgressProxy = "proxy"
	EgressScope = "scope"
)

const egressChain = "ARTEX-EXEC"

// ResolveEgress reads ARTEX_EXEC_EGRESS.
func ResolveEgress(getenv func(string) string) (string, error) {
	switch mode := strings.ToLower(strings.TrimSpace(getenv("ARTEX_EXEC_EGRESS"))); mode {
	case "", EgressOff:
		return EgressOff, nil
	case EgressProxy, EgressScope:
		return mode, nil
	default:
		return "", fmt.Errorf("ARTEX_EXEC_EGRESS=%q must be off, proxy or scope", mode)
	}
}

// EgressUnavailable is why the executor firewall cannot apply, or empty.
// It tells executors apart from the server only by uid, so it needs the
// privilege drop, and it leaves them the recording proxy as their way out,
// so it needs the proxy.
func EgressUnavailable(drop, proxy bool) string {
	switch {
	case !drop:
		return "commands do not run as executor uids (needs serve as root on Linux)"
	case !proxy:
		return "the recording proxy is off (needs --proxy)"
	}
	return ""
}

// ExecFirewall restricts what the executor uids, every conversation's and
// the base id capture_command_output runs as, may send: an OUTPUT jump on
// the whole uid range into a chain that accepts loopback, where the
// recording proxy and the hook endpoint listen, replies, DNS to the
// system's resolvers, the proxy's own address when it listens beyond
// loopback, and the allowed prefixes, and rejects the rest.
//
// Each serve gets a chain of its own, ARTEX-EXEC- and a random suffix, so
// serves sharing a network namespace never remove each other's rules. The
// jump's comment names the owner's pid and pid namespace, which is how a
// later Install tells a chain left by a crashed serve from a live one.
type ExecFirewall struct {
	chain, pidNS   string
	pid            int
	uidFrom, uidTo int
	nameservers    []netip.Addr
	proxies        []netip.AddrPort
	families       []egressFamily
	run            func(stdin string, args ...string) (string, error)
	alive          func(pid int) bool
	ipv6InUse      func() bool
	warn           func(msg string, args ...any)
	applied        string
}

func NewExecFirewall(baseUID int, nameservers []netip.Addr, proxies []netip.AddrPort) *ExecFirewall {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return &ExecFirewall{
		chain:       egressChain + "-" + hex.EncodeToString(suffix),
		pidNS:       pidNamespace(),
		pid:         os.Getpid(),
		uidFrom:     baseUID,
		uidTo:       baseUID + execIDRange - 1,
		nameservers: nameservers,
		proxies:     proxies,
		run:         runIPTables,
		alive:       processAlive,
		ipv6InUse:   hostIPv6InUse,
		warn:        slog.Warn,
	}
}

type egressFamily struct {
	v6       bool
	iptables string
}

var egressFamilies = []egressFamily{{false, "iptables"}, {true, "ip6tables"}}

// Install first removes the chains of serves that are gone, then loads its
// own chain with allow and hooks it into OUTPUT in one iptables-restore per
// family, for IPv4 and IPv6. Where ip6tables fails and the host has no IPv6
// beyond loopback, it restricts IPv4 only; otherwise a failure removes what
// it installed.
func (f *ExecFirewall) Install(allow []netip.Prefix) error {
	for _, fam := range egressFamilies {
		f.removeStale(fam)
	}
	f.families = nil
	var all string
	for _, fam := range egressFamilies {
		rules := egressRules(fam.v6, f.chain, f.nameservers, f.proxies, allow)
		hooked := strings.TrimSuffix(rules, "COMMIT\n") + "-I OUTPUT 1 " + strings.Join(f.jumpArgs(), " ") + "\nCOMMIT\n"
		if _, err := f.run(hooked, fam.iptables+"-restore", "--noflush"); err != nil {
			if fam.v6 {
				if !f.ipv6InUse() {
					f.warn("ip6tables is unusable and the host has no IPv6 beyond loopback; executors' egress is restricted for IPv4 only", "err", err)
					continue
				}
				err = fmt.Errorf("IPv6 is configured beyond lo, so ip6tables must work: %w", err)
			}
			f.Remove()
			return err
		}
		f.families = append(f.families, fam)
		all += rules
	}
	f.applied = all
	return nil
}

// Update replaces the chain's rules, atomically per family, when allow
// changed them.
func (f *ExecFirewall) Update(allow []netip.Prefix) error {
	var all string
	rules := make([]string, len(f.families))
	for i, fam := range f.families {
		rules[i] = egressRules(fam.v6, f.chain, f.nameservers, f.proxies, allow)
		all += rules[i]
	}
	if all == f.applied {
		return nil
	}
	for i, fam := range f.families {
		if _, err := f.run(rules[i], fam.iptables+"-restore", "--noflush"); err != nil {
			f.applied = ""
			return err
		}
	}
	f.applied = all
	return nil
}

// Remove unhooks and deletes the chain. It is best effort.
func (f *ExecFirewall) Remove() {
	for _, fam := range f.families {
		_, _ = f.run("", append([]string{fam.iptables, "-D", "OUTPUT"}, f.jumpArgs()...)...)
		_, _ = f.run("", fam.iptables, "-F", f.chain)
		_, _ = f.run("", fam.iptables, "-X", f.chain)
	}
	f.families = nil
	f.applied = ""
}

// removeStale deletes, for one family, the egress chains and jumps whose
// owner is gone: those without an owner, from before chains were per
// serve or left without a jump, and those whose owner shares this pid
// namespace and no longer runs. A live chain whose uids overlap this one's
// is reported, once for both families, since the most recently installed
// jump decides for both.
func (f *ExecFirewall) removeStale(fam egressFamily) {
	listing, err := f.run("", fam.iptables, "-S")
	if err != nil {
		return
	}
	for _, c := range parseEgressChains(listing) {
		if c.pid != 0 && (c.pidNS == "" || c.pidNS != f.pidNS || f.alive(c.pid)) {
			if !fam.v6 && c.uidFrom <= f.uidTo && f.uidFrom <= c.uidTo {
				f.warn("another serve's executor egress chain covers some of the same uids; the most recently started serve's rules apply to them, so give each serve its own ARTEX_EXEC_UID range", "chain", c.name, "pid", c.pid)
			}
			continue
		}
		var b strings.Builder
		b.WriteString("*filter\n")
		for _, j := range c.jumps {
			b.WriteString("-D" + strings.TrimPrefix(j, "-A") + "\n")
		}
		fmt.Fprintf(&b, "-F %s\n-X %s\nCOMMIT\n", c.name, c.name)
		if _, err := f.run(b.String(), fam.iptables+"-restore", "--noflush"); err != nil {
			f.warn("removing a stale executor egress chain failed", "chain", c.name, "err", err)
			continue
		}
		slog.Info("removed a stale executor egress chain", "chain", c.name, "family", fam.iptables)
	}
}

func (f *ExecFirewall) jumpArgs() []string {
	return []string{"-m", "owner", "--uid-owner", f.UIDRange(), "-m", "comment", "--comment", f.owner(), "-j", f.chain}
}

func (f *ExecFirewall) owner() string {
	return "artex-cc:pid=" + strconv.Itoa(f.pid) + ":pidns=" + f.pidNS
}

// UIDRange is the uids the firewall applies to, as iptables writes it.
func (f *ExecFirewall) UIDRange() string {
	return strconv.Itoa(f.uidFrom) + "-" + strconv.Itoa(f.uidTo)
}

// Chain is the name of the firewall's chain.
func (f *ExecFirewall) Chain() string { return f.chain }

// IPv4Only reports whether Install restricted IPv4 only.
func (f *ExecFirewall) IPv4Only() bool { return len(f.families) == 1 }

type egressChainInfo struct {
	name           string
	jumps          []string
	pid            int
	pidNS          string
	uidFrom, uidTo int
}

// parseEgressChains finds the egress chains in iptables -S output, with
// the OUTPUT rules that jump to each and the owner and uids those name.
func parseEgressChains(listing string) []egressChainInfo {
	var out []egressChainInfo
	byName := map[string]int{}
	get := func(name string) *egressChainInfo {
		i, ok := byName[name]
		if !ok {
			i = len(out)
			byName[name] = i
			out = append(out, egressChainInfo{name: name})
		}
		return &out[i]
	}
	isEgress := func(name string) bool {
		suffix, ok := strings.CutPrefix(name, egressChain+"-")
		return name == egressChain || ok && len(suffix) == 8 && strings.Trim(suffix, "0123456789abcdef") == ""
	}
	for line := range strings.SplitSeq(listing, "\n") {
		line = strings.TrimSpace(line)
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "-N" && isEgress(f[1]) {
			get(f[1])
			continue
		}
		if len(f) < 2 || f[0] != "-A" || f[1] != "OUTPUT" {
			continue
		}
		vals := map[string]string{}
		for i := 2; i+1 < len(f); i++ {
			vals[f[i]] = strings.Trim(f[i+1], `"`)
		}
		target := vals["-j"]
		if !isEgress(target) {
			continue
		}
		c := get(target)
		c.jumps = append(c.jumps, line)
		for kv := range strings.SplitSeq(strings.TrimPrefix(vals["--comment"], "artex-cc:"), ":") {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "pid":
				c.pid, _ = strconv.Atoi(v)
			case "pidns":
				c.pidNS = v
			}
		}
		from, to, ok := strings.Cut(vals["--uid-owner"], "-")
		if !ok {
			to = from
		}
		c.uidFrom, _ = strconv.Atoi(from)
		c.uidTo, _ = strconv.Atoi(to)
	}
	return out
}

// egressRules is the iptables-restore input that replaces the chain's rules
// for one address family, leaving the rest of the filter table alone.
func egressRules(v6 bool, chain string, nameservers []netip.Addr, proxies []netip.AddrPort, allow []netip.Prefix) string {
	var b strings.Builder
	fmt.Fprintf(&b, "*filter\n:%s - [0:0]\n", chain)
	rule := func(format string, a ...any) {
		fmt.Fprintf(&b, "-A %s "+format+"\n", append([]any{chain}, a...)...)
	}
	rule("-o lo -j ACCEPT")
	rule("-m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT")
	for _, ns := range nameservers {
		ns = ns.Unmap().WithZone("")
		if ns.Is6() != v6 || ns.IsLoopback() {
			continue
		}
		for _, proto := range []string{"udp", "tcp"} {
			rule("-d %s -p %s --dport 53 -j ACCEPT", netip.PrefixFrom(ns, ns.BitLen()), proto)
		}
	}
	for _, p := range proxies {
		if p.Addr().Is6() == v6 {
			rule("-d %s -p tcp --dport %d -j ACCEPT", netip.PrefixFrom(p.Addr(), p.Addr().BitLen()), p.Port())
		}
	}
	for _, p := range allow {
		if p.Addr().Is6() == v6 {
			rule("-d %s -j ACCEPT", p)
		}
	}
	rule("-p tcp -j REJECT --reject-with tcp-reset")
	if v6 {
		rule("-j REJECT --reject-with icmp6-port-unreachable")
	} else {
		rule("-j REJECT --reject-with icmp-port-unreachable")
	}
	b.WriteString("COMMIT\n")
	return b.String()
}

// ScopeEgress is what executors may reach directly in scope mode: every IP
// and CIDR rule, and the addresses each domain rule's own name resolves to.
// Names under a domain rule that are not themselves rules stay reachable
// only through the proxy, since they cannot be listed in advance. A rule
// refused as too broad, or a name that does not resolve, adds nothing.
func ScopeEgress(ctx context.Context, rules []tools.ScopeRule, lookup func(context.Context, string) ([]netip.Addr, error)) []netip.Prefix {
	seen := map[netip.Prefix]bool{}
	var out []netip.Prefix
	add := func(p netip.Prefix) {
		p = p.Masked()
		if !p.IsValid() || p.Addr().IsUnspecified() || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	host := func(a netip.Addr) netip.Prefix {
		a = a.Unmap().WithZone("")
		return netip.PrefixFrom(a, a.BitLen())
	}
	for _, r := range rules {
		v := strings.TrimSpace(r.Value)
		switch r.Kind {
		case "ip", "cidr":
			if p, err := netip.ParsePrefix(v); err == nil {
				if p.Addr().Is4In6() {
					p = netip.PrefixFrom(p.Addr().Unmap(), max(p.Bits()-96, 0))
				}
				add(p)
			} else if a, err := netip.ParseAddr(v); err == nil {
				add(host(a))
			}
		case "root_domain", "subdomain", "domain":
			name := strings.TrimSuffix(strings.TrimPrefix(v, "*."), ".")
			if a, err := netip.ParseAddr(name); err == nil {
				add(host(a))
				continue
			}
			addrs, err := lookup(ctx, name)
			if err != nil {
				continue
			}
			for _, a := range addrs {
				add(host(a))
			}
		}
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	return out
}

// proxyLookupTimeout bounds ProxyEgress's lookup of the proxy's host name.
const proxyLookupTimeout = 10 * time.Second

// ProxyEgress is where executors reach the recording proxy listening on
// listen, a host and port, beyond loopback: the addresses its host names,
// looked up within proxyLookupTimeout. A listener on loopback or on every
// interface is reached through loopback, which the chain allows anyway, so
// it adds nothing.
func ProxyEgress(ctx context.Context, listen string, lookup func(context.Context, string) ([]netip.Addr, error)) ([]netip.AddrPort, error) {
	host, portStr, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("proxy port %q: %w", portStr, err)
	}
	if host == "" || host == "localhost" {
		return nil, nil
	}
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = append(addrs, a)
	} else {
		lctx, cancel := context.WithTimeout(ctx, proxyLookupTimeout)
		addrs, err = lookup(lctx, host)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("resolving the proxy address %q: %w", host, err)
		}
	}
	var out []netip.AddrPort
	for _, a := range addrs {
		a = a.Unmap().WithZone("")
		if a.IsLoopback() || a.IsUnspecified() {
			continue
		}
		out = append(out, netip.AddrPortFrom(a, uint16(port)))
	}
	return out, nil
}

// Nameservers lists the nameserver addresses in resolv.conf content.
func Nameservers(resolvConf []byte) []netip.Addr {
	var out []netip.Addr
	for line := range strings.SplitSeq(string(resolvConf), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		if a, err := netip.ParseAddr(f[1]); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// ipv6InUse reports whether /proc/net/if_inet6 and /proc/net/ipv6_route
// content show an IPv6 address or route on an interface other than lo,
// link-local included, since that is enough to reach a host on the link.
func ipv6InUse(ifInet6, routes []byte) bool {
	for _, table := range [][]byte{ifInet6, routes} {
		for line := range strings.SplitSeq(string(table), "\n") {
			if f := strings.Fields(line); len(f) > 0 && f[len(f)-1] != "lo" {
				return true
			}
		}
	}
	return false
}

func hostIPv6InUse() bool {
	addrs, _ := os.ReadFile("/proc/net/if_inet6")
	routes, _ := os.ReadFile("/proc/net/ipv6_route")
	return ipv6InUse(addrs, routes)
}

func processAlive(pid int) bool {
	_, err := os.Stat("/proc/" + strconv.Itoa(pid))
	return err == nil
}

// pidNamespace is this process's pid namespace inode, empty where there is
// none to read.
func pidNamespace() string {
	link, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(link, "pid:["), "]")
}

func runIPTables(stdin string, args ...string) (string, error) {
	cmd := exec.Command(args[0], args[1:]...) //nolint:gosec // fixed iptables binaries with generated rules
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return string(out), nil
}
