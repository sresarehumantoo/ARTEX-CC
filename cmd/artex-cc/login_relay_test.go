package main

import (
	"bufio"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCallbackPort(t *testing.T) {
	for _, tc := range []struct {
		url  string
		port int
	}{
		{"https://claude.com/cai/oauth/authorize?code=true&redirect_uri=http%3A%2F%2Flocalhost%3A54547%2Fcallback&state=s", 54547},
		{"https://claude.com/cai/oauth/authorize?redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback", 0},
		{"https://claude.com/cai/oauth/authorize?redirect_uri=http%3A%2F%2Flocalhost%2Fcallback", 0},
	} {
		port, err := callbackPort(tc.url)
		if port != tc.port || (tc.port == 0) != (err != nil) {
			t.Errorf("callbackPort(%q) = %d, %v", tc.url, port, err)
		}
	}
}

func TestLoginCallbackRelay(t *testing.T) {
	var ip net.IP
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() && n.IP.To4() != nil {
			ip = n.IP
			break
		}
	}
	if ip == nil {
		t.Skip("no non-loopback IPv4 address")
	}
	claude, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer claude.Close()
	go func() {
		c, err := claude.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		line, _ := bufio.NewReader(c).ReadString('\n')
		io.WriteString(c, "got "+line) //nolint:errcheck
	}()
	port := claude.Addr().(*net.TCPAddr).Port

	r, err := newLoginCallbackRelay()
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			r.close()
		}
	}()
	authorize := "https://claude.com/cai/oauth/authorize?redirect_uri=http%3A%2F%2Flocalhost%3A" + strconv.Itoa(port) + "%2Fcallback&state=s"
	if out, err := exec.Command(r.browser, authorize).CombinedOutput(); err != nil {
		t.Fatalf("browser helper: %v %s", err, out)
	}
	stderr := &strings.Builder{}
	watched := make(chan struct{})
	go func() { r.watch(stderr); close(watched) }()
	select {
	case <-watched:
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not pick up the URL")
	}
	if !strings.Contains(stderr.String(), authorize) {
		t.Errorf("stderr = %q", stderr.String())
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "GET /callback\n") //nolint:errcheck
	reply, _ := bufio.NewReader(c).ReadString('\n')
	if reply != "got GET /callback\n" {
		t.Errorf("reply = %q", reply)
	}
	r.close()
	closed = true
	if _, err := os.Stat(filepath.Dir(r.browser)); !os.IsNotExist(err) {
		t.Errorf("helper dir left behind: %v", err)
	}
}
