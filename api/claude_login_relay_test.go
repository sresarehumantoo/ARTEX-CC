package api

import (
	"bufio"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
		port, err := CallbackPort(tc.url)
		if port != tc.port || (tc.port == 0) != (err != nil) {
			t.Errorf("CallbackPort(%q) = %d, %v", tc.url, port, err)
		}
	}
}

func nonLoopbackIPv4(t *testing.T) net.IP {
	t.Helper()
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() && n.IP.To4() != nil {
			return n.IP
		}
	}
	t.Skip("no non-loopback IPv4 address")
	return nil
}

func TestLoginBrowserRelay(t *testing.T) {
	ip := nonLoopbackIPv4(t)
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

	b, err := NewLoginBrowser()
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			b.Close()
		}
	}()
	if info, err := os.Stat(filepath.Dir(b.Path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("helper dir: %v %v", info, err)
	}
	authorize := "https://claude.com/cai/oauth/authorize?redirect_uri=http%3A%2F%2Flocalhost%3A" + strconv.Itoa(port) + "%2Fcallback&state=s"
	if out, err := exec.Command(b.Path, authorize).CombinedOutput(); err != nil {
		t.Fatalf("browser helper: %v %s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := b.WaitURL(ctx)
	if err != nil || got != authorize {
		t.Fatalf("WaitURL = %q, %v", got, err)
	}
	if err := b.Relay(port); err != nil {
		t.Fatal(err)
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
	b.Close()
	closed = true
	if _, err := os.Stat(filepath.Dir(b.Path)); !os.IsNotExist(err) {
		t.Errorf("helper dir left behind: %v", err)
	}
	if _, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)), time.Second); err == nil {
		t.Error("relay still listening after Close")
	}
}
