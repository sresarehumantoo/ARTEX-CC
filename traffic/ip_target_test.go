package traffic

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"
)

// A host certificate for an IP address carries it as an IP SAN and has no DNS
// name; one for a host name carries that name as its only DNS SAN, as written.
func TestHostCertSANs(t *testing.T) {
	ca, err := loadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.GetRootCA())
	for _, tc := range []struct {
		host string
		ips  []net.IP
		dns  []string
	}{
		{host: "10.0.0.5", ips: []net.IP{net.ParseIP("10.0.0.5")}},
		{host: "127.0.0.1", ips: []net.IP{net.ParseIP("127.0.0.1")}},
		{host: "::1", ips: []net.IP{net.IPv6loopback}},
		{host: "Target.Example", dns: []string{"Target.Example"}},
	} {
		t.Run(tc.host, func(t *testing.T) {
			c, err := ca.GetCert(tc.host)
			if err != nil {
				t.Fatal(err)
			}
			leaf, err := x509.ParseCertificate(c.Certificate[0])
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(leaf.DNSNames, tc.dns) {
				t.Errorf("DNS SANs = %q, want %q", leaf.DNSNames, tc.dns)
			}
			if !slices.EqualFunc(leaf.IPAddresses, tc.ips, net.IP.Equal) {
				t.Errorf("IP SANs = %v, want %v", leaf.IPAddresses, tc.ips)
			}
			if _, err := leaf.Verify(x509.VerifyOptions{DNSName: tc.host, Roots: roots}); err != nil {
				t.Errorf("verify against the CA: %v", err)
			}
		})
	}
}

// tlsTarget serves "ok" over HTTPS on addr and returns its port, or "" when
// addr cannot be listened on.
func tlsTarget(t *testing.T, addr string) string {
	t.Helper()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return ""
	}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	s.Listener.Close()
	s.Listener = ln
	s.StartTLS()
	t.Cleanup(s.Close)
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

// Clients that trust only the ARTEX CA reach an HTTPS target through the
// proxy by IP literal, for which a TLS client sends no SNI, as well as by name.
func TestProxyInterceptsIPLiteralTargets(t *testing.T) {
	v4 := tlsTarget(t, "127.0.0.1:0")
	if v4 == "" {
		t.Fatal("cannot listen on 127.0.0.1")
	}
	targets := []string{"127.0.0.1:" + v4, "localhost:" + v4}
	if v6 := tlsTarget(t, "[::1]:0"); v6 != "" {
		targets = append(targets, "[::1]:"+v6)
	} else {
		t.Log("no IPv6 loopback: [::1] not tested")
	}

	tr := startProxy(t)
	caPEM, err := os.ReadFile(tr.CACertPath())
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		t.Fatal("no certificate in the CA file")
	}
	proxyURL := &url.URL{Scheme: "http", Host: tr.Addr()}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		Proxy:             http.ProxyURL(proxyURL),
		TLSClientConfig:   &tls.Config{RootCAs: roots},
		DisableKeepAlives: true,
	}}
	curl, _ := exec.LookPath("curl")

	for _, hostPort := range targets {
		target := "https://" + hostPort + "/"
		t.Run(hostPort+"/go", func(t *testing.T) {
			res, err := client.Get(target)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != http.StatusOK || string(body) != "ok" {
				t.Fatalf("status %d, body %q", res.StatusCode, body)
			}
			host, _, _ := net.SplitHostPort(hostPort)
			ip := net.ParseIP(host)
			if ip == nil {
				return
			}
			leaf := res.TLS.PeerCertificates[0]
			if len(leaf.DNSNames) != 0 {
				t.Errorf("DNS SANs = %q, want none", leaf.DNSNames)
			}
			if !slices.EqualFunc(leaf.IPAddresses, []net.IP{ip}, net.IP.Equal) {
				t.Errorf("IP SANs = %v, want [%v]", leaf.IPAddresses, ip)
			}
		})
		t.Run(hostPort+"/curl", func(t *testing.T) {
			if curl == "" {
				t.Skip("curl not installed")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, curl, "-q", "--silent", "--show-error", "--fail", "--globoff",
				"--proxy", proxyURL.String(), "--noproxy", "", "--cacert", tr.CACertPath(), target)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
			out, err := cmd.CombinedOutput()
			if err != nil || string(out) != "ok" {
				t.Fatalf("curl: %v: %s", err, out)
			}
		})
	}
}
