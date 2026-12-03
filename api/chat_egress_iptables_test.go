package api

import (
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// TestExecFirewallIPTables installs, updates and removes a real chain, and
// checks that the install removes a dead serve's chain and the shared chain
// of earlier versions, and that a second serve's chain with the same rules
// goes behind it and takes the front once it is removed. It changes the firewall of the network namespace it
// runs in, so it runs only as root with ARTEX_TEST_IPTABLES=1, as in a
// throwaway container with NET_ADMIN.
func TestExecFirewallIPTables(t *testing.T) {
	if os.Getenv("ARTEX_TEST_IPTABLES") != "1" || os.Geteuid() != 0 {
		t.Skip("set ARTEX_TEST_IPTABLES=1 and run as root in a throwaway network namespace")
	}
	list := func(cmd string) string {
		out, err := runIPTables("", cmd, "-S")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	dead := NewExecFirewall(30001, nil, nil, "")
	dead.pid = 4194000
	for processAlive(dead.pid) {
		dead.pid++
	}
	if err := dead.Install(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := runIPTables("*filter\n:ARTEX-EXEC - [0:0]\n-A ARTEX-EXEC -j REJECT\n-I OUTPUT 1 -m owner --uid-owner 40001-40010 -j ARTEX-EXEC\nCOMMIT\n", "iptables-restore", "--noflush"); err != nil {
		t.Fatal(err)
	}

	fw := NewExecFirewall(10001, []netip.Addr{netip.MustParseAddr("192.0.2.53")}, nil, "scope")
	if err := fw.Install([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fw.Remove)
	v4 := list("iptables")
	t.Logf("after install:\n%s", v4)
	jump := "-A OUTPUT -m owner --uid-owner 10001-60000 -m comment --comment \"artex-cc:pid=" + strconv.Itoa(os.Getpid())
	if !strings.Contains(v4, jump) || !strings.Contains(v4, "-A "+fw.Chain()+" -d 10.0.0.0/24 -j ACCEPT") {
		t.Errorf("own chain missing")
	}
	if strings.Contains(v4, dead.Chain()) || strings.Contains(v4, "-j ARTEX-EXEC\n") || strings.Contains(v4, "-N ARTEX-EXEC\n") {
		t.Errorf("a stale chain survived the install")
	}
	if !fw.IPv4Only() && !strings.Contains(list("ip6tables"), fw.Chain()) {
		t.Errorf("no IPv6 chain")
	}

	if err := fw.Update([]netip.Prefix{netip.MustParsePrefix("10.0.1.0/24")}); err != nil {
		t.Fatal(err)
	}
	v4 = list("iptables")
	if !strings.Contains(v4, "-A "+fw.Chain()+" -d 10.0.1.0/24 -j ACCEPT") || strings.Contains(v4, "10.0.0.0/24") || strings.Count(v4, "-j "+fw.Chain()) != 1 {
		t.Errorf("after update:\n%s", v4)
	}

	twin := NewExecFirewall(10001, []netip.Addr{netip.MustParseAddr("192.0.2.53")}, nil, "scope")
	sleeper := exec.Command("sleep", "60")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() })
	twin.pid = sleeper.Process.Pid
	if err := twin.Install(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(twin.Remove)
	outputJumps := func() []string {
		var out []string
		for _, l := range strings.Split(list("iptables"), "\n") {
			if strings.HasPrefix(l, "-A OUTPUT ") {
				out = append(out, l[strings.LastIndex(l, " ")+1:])
			}
		}
		return out
	}
	if got := outputJumps(); len(got) != 2 || got[0] != fw.Chain() || got[1] != twin.Chain() {
		t.Errorf("an equivalent serve's chain did not go behind the first: OUTPUT jumps to %v", got)
	}
	fw.Remove()
	if got := outputJumps(); len(got) != 1 || got[0] != twin.Chain() {
		t.Errorf("after the first serve's chain was removed: OUTPUT jumps to %v", got)
	}
	twin.Remove()

	if v4, v6 := list("iptables"), list("ip6tables"); strings.Contains(v4+v6, "ARTEX-EXEC") {
		t.Errorf("after remove:\n%s\n%s", v4, v6)
	}
}
