package traffic

import (
	"io"
	"net"
	"testing"
	"time"
)

// remoteAddrConn reports a chosen remote address so negotiateAuth can be driven
// as if the client connected from that address.
type remoteAddrConn struct {
	net.Conn
	remote net.Addr
}

func (c remoteAddrConn) RemoteAddr() net.Addr { return c.remote }

// negotiateFrom runs negotiateAuth for a client at remote that offers methods
// and, when the server selects username/password, sends user/pass. It returns
// the server's method selection, the RFC 1929 status (0xFF when there was no
// subnegotiation) and negotiateAuth's result.
func negotiateFrom(t *testing.T, tr *Traffic, remote net.Addr, methods []byte, user, pass string) (selected, status byte, attr Attribution, ok bool) {
	t.Helper()
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	type result struct {
		attr Attribution
		ok   bool
	}
	done := make(chan result, 1)
	go func() {
		a, ok := (&socks5Server{t: tr}).negotiateAuth(remoteAddrConn{Conn: server, remote: remote})
		done <- result{a, ok}
	}()

	if _, err := client.Write(append([]byte{socks5Version, byte(len(methods))}, methods...)); err != nil {
		t.Fatalf("write greeting: %v", err)
	}
	var sel [2]byte
	if _, err := io.ReadFull(client, sel[:]); err != nil {
		t.Fatalf("read method selection: %v", err)
	}
	status = 0xFF
	if sel[1] == socks5AuthUserPass {
		msg := []byte{socks5UserPassVer, byte(len(user))}
		msg = append(msg, user...)
		msg = append(msg, byte(len(pass)))
		msg = append(msg, pass...)
		if _, err := client.Write(msg); err != nil {
			t.Fatalf("write credentials: %v", err)
		}
		var resp [2]byte
		if _, err := io.ReadFull(client, resp[:]); err != nil {
			t.Fatalf("read auth response: %v", err)
		}
		status = resp[1]
	}
	r := <-done
	return sel[1], status, r.attr, r.ok
}

var (
	loopbackClient = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 40000}
	remoteClient   = &net.TCPAddr{IP: net.ParseIP("203.0.113.7"), Port: 40000}
	bothMethods    = []byte{socks5AuthNone, socks5AuthUserPass}
)

func TestSOCKS5LoopbackClientAdmitted(t *testing.T) {
	tr := openTestTraffic(t)
	tr.SetTagKey(testTagKey)
	mac, _ := MintProxyTag(testTagKey, "chat/abc")

	for _, ip := range []string{"127.0.0.1", "::1"} {
		remote := &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000}
		sel, _, attr, ok := negotiateFrom(t, tr, remote, []byte{socks5AuthNone}, "", "")
		if !ok || sel != socks5AuthNone || attr.TagValid != nil || attr.ClientAddr != ip {
			t.Fatalf("%s no-auth: selected=%#x ok=%v attr=%+v", ip, sel, ok, attr)
		}
	}

	sel, status, attr, ok := negotiateFrom(t, tr, loopbackClient, bothMethods, "chat/abc", mac)
	if !ok || sel != socks5AuthUserPass || status != 0 || attr.Identity != "chat/abc" || attr.TagValid == nil || !*attr.TagValid {
		t.Fatalf("tagged: selected=%#x status=%#x ok=%v attr=%+v", sel, status, ok, attr)
	}

	_, status, attr, ok = negotiateFrom(t, tr, loopbackClient, bothMethods, "chat/abc", "forged")
	if !ok || status != 0 || attr.TagValid == nil || *attr.TagValid {
		t.Fatalf("a bad MAC from loopback is admitted as an invalid tag: status=%#x ok=%v attr=%+v", status, ok, attr)
	}
}

func TestSOCKS5RemoteClientNeedsCredentials(t *testing.T) {
	tr := openTestTraffic(t)
	tr.SetTagKey(testTagKey)

	sel, _, _, ok := negotiateFrom(t, tr, remoteClient, bothMethods, "artex", "secret")
	if ok {
		t.Fatalf("without ARTEX_PROXY_AUTH a remote client was admitted (selected %#x)", sel)
	}

	tr.SetProxyAuth("artex", "secret")
	mac, _ := MintProxyTag(testTagKey, "ops/alice")
	for _, tc := range []struct {
		name       string
		methods    []byte
		user, pass string
		want       bool
		identity   string
	}{
		{"no auth offered", []byte{socks5AuthNone}, "", "", false, ""},
		{"proxy credentials", bothMethods, "artex", "secret", true, ""},
		{"wrong password", bothMethods, "artex", "nope", false, ""},
		{"tag carrying the password", bothMethods, "ops/alice", mac + ".secret", true, "ops/alice"},
		{"tag without the password", bothMethods, "ops/alice", mac, false, ""},
		{"tag with a wrong password", bothMethods, "ops/alice", mac + ".nope", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sel, status, attr, ok := negotiateFrom(t, tr, remoteClient, tc.methods, tc.user, tc.pass)
			if ok != tc.want {
				t.Fatalf("selected=%#x status=%#x ok=%v, want %v", sel, status, ok, tc.want)
			}
			if !ok && sel == socks5AuthUserPass && status == 0 {
				t.Fatal("refused client was told it authenticated")
			}
			if ok && attr.Identity != tc.identity {
				t.Fatalf("identity = %q, want %q", attr.Identity, tc.identity)
			}
			if ok && attr.ClientAddr != "203.0.113.7" {
				t.Fatalf("client address = %q", attr.ClientAddr)
			}
		})
	}
}

func TestSOCKS5RequireTag(t *testing.T) {
	tr := openTestTraffic(t)
	tr.SetTagKey(testTagKey)
	tr.SetRequireTag(true)
	mac, _ := MintProxyTag(testTagKey, "chat/abc")

	if sel, _, _, ok := negotiateFrom(t, tr, loopbackClient, []byte{socks5AuthNone}, "", ""); ok || sel != socks5AuthNoAccept {
		t.Fatalf("untagged loopback client: selected=%#x ok=%v, want refused", sel, ok)
	}
	if _, status, _, ok := negotiateFrom(t, tr, loopbackClient, bothMethods, "chat/abc", "forged"); ok || status == 0 {
		t.Fatalf("invalid tag: status=%#x ok=%v, want refused", status, ok)
	}
	if _, status, _, ok := negotiateFrom(t, tr, loopbackClient, bothMethods, "chat/abc", mac); !ok || status != 0 {
		t.Fatalf("valid tag: status=%#x ok=%v, want admitted", status, ok)
	}
}
