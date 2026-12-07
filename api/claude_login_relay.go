package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LoginBrowser is what claude auth login runs as BROWSER: a 0700 script that
// hands the authorize URL to this process. The URL carries the login's state
// and PKCE challenge, not a credential. Relay then lets a browser outside a
// container finish the login through claude's localhost callback: claude
// listens on 127.0.0.1 only, on a port the kernel picks, so the relay
// forwards connections to this machine's other addresses on that port to
// claude's listener. It copies bytes without reading them, so the
// authorization code goes from the browser to claude unseen.
type LoginBrowser struct {
	dir  string
	Path string

	mu        sync.Mutex
	listeners []net.Listener
}

func NewLoginBrowser() (*LoginBrowser, error) {
	dir, err := os.MkdirTemp("", "artex-login-")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "browser")
	urlFile := filepath.Join(dir, "url")
	script := "#!/bin/sh\nprintf '%s\\n' \"$1\" > '" + urlFile + ".tmp' && mv '" + urlFile + ".tmp' '" + urlFile + "'\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		os.RemoveAll(dir) //nolint:errcheck
		return nil, err
	}
	return &LoginBrowser{dir: dir, Path: path}, nil
}

// WaitURL returns the URL claude opened, once it has.
func (b *LoginBrowser) WaitURL(ctx context.Context) (string, error) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		raw, err := os.ReadFile(filepath.Join(b.dir, "url"))
		if err == nil {
			return strings.TrimSpace(string(raw)), nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
		}
	}
}

// CallbackPort is the port of the localhost redirect in an authorize URL.
func CallbackPort(authorize string) (int, error) {
	u, err := url.Parse(authorize)
	if err != nil {
		return 0, errors.New("unreadable sign-in address")
	}
	redirect, err := url.Parse(u.Query().Get("redirect_uri"))
	if err != nil || (redirect.Hostname() != "localhost" && redirect.Hostname() != "127.0.0.1") {
		return 0, errors.New("the sign-in address has no localhost callback")
	}
	port, err := strconv.Atoi(redirect.Port())
	if err != nil || port <= 0 || port > 65535 {
		return 0, errors.New("the sign-in address has no callback port")
	}
	return port, nil
}

// Relay forwards port on every address of this machine but loopback and
// link-local ones to the same port on 127.0.0.1, until Close.
func (b *LoginBrowser) Relay(port int) error {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() || ipnet.IP.IsLinkLocalUnicast() {
			continue
		}
		ln, err := net.Listen("tcp", net.JoinHostPort(ipnet.IP.String(), strconv.Itoa(port)))
		if err != nil {
			continue
		}
		b.listeners = append(b.listeners, ln)
		go relayAccept(ln, port)
	}
	if len(b.listeners) == 0 {
		return fmt.Errorf("could not listen on port %d of any address but loopback", port)
	}
	return nil
}

func relayAccept(ln net.Listener, port int) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			up, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 5*time.Second)
			if err != nil {
				return
			}
			defer up.Close()
			go func() {
				io.Copy(up, c)                 //nolint:errcheck
				up.(*net.TCPConn).CloseWrite() //nolint:errcheck
			}()
			io.Copy(c, up) //nolint:errcheck
		}()
	}
}

// Close stops relaying and removes the script.
func (b *LoginBrowser) Close() {
	b.mu.Lock()
	for _, ln := range b.listeners {
		ln.Close() //nolint:errcheck
	}
	b.listeners = nil
	b.mu.Unlock()
	os.RemoveAll(b.dir) //nolint:errcheck
}
